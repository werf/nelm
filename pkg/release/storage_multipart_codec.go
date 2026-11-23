package release

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"

	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

const (
	multipartAttempts            = 3
	multipartChunkKey            = "chunk"
	multipartGenerationLabel     = "werf.io/nelm-storage-generation"
	multipartGroupLabel          = "werf.io/nelm-storage-group"
	multipartHeadPhaseAnnotation = "werf.io/nelm-head-phase"
	multipartHeadPhasePreparing  = "preparing"
	multipartManifest            = `!!int "This release uses Nelm multipart storage. Manage it with Nelm."`
	multipartMessage             = "This release uses Nelm multipart storage. Manage it with Nelm."
	multipartObjectLimit         = 1 << 20
	multipartOriginAnnotation    = "werf.io/nelm-release-origin"
	multipartOwner               = "nelm"
	multipartPhaseAborted        = "aborted"
	multipartPhasePreparing      = "preparing"
	multipartPhasePublished      = "published"
	multipartRoleLabel           = "werf.io/nelm-storage-role"
	multipartStateKey            = "state.json"
)

var multipartGroups = []string{"resources", "config", "defaults", "archive"}

type RevisionState struct {
	Status        helmreleasecommon.Status `json:"status"`
	FirstDeployed time.Time                `json:"first_deployed,omitzero"`
	LastDeployed  time.Time                `json:"last_deployed,omitzero"`
	Deleted       time.Time                `json:"deleted,omitzero"`
	Description   string                   `json:"description,omitempty"`
}

type LoadRevisionDataOptions struct {
	Archive   bool
	Config    bool
	Defaults  bool
	Resources bool
}

// RevisionData is a read projection. Loaded distinguishes unrequested groups from empty ones;
// the projection cannot be passed to Create or Update.
type RevisionData struct {
	Archive          *chartv2.Chart
	ArchiveResources map[string][]runtime.Object
	Chart            *ReleaseSummaryChart
	Config           map[string]any
	Defaults         map[string]any
	Labels           map[string]string
	Loaded           LoadRevisionDataOptions
	Multipart        bool
	Published        bool
	Resources        *RevisionResources
	Revision         Revision
	State            RevisionState
}

type RevisionResources struct {
	Manifest         string              `json:"manifest"`
	Hooks            []*helmrelease.Hook `json:"hooks"`
	UnstoredManifest string              `json:"unstored_manifest"`
	Notes            string              `json:"notes"`
	ApplyMethod      string              `json:"apply_method"`
	Patches          []RevisionPatchFile `json:"patches"`
}

type RevisionPatchFile struct {
	ChartScope string `json:"chartScope"`
	Data       []byte `json:"data"`
}

type multipartState struct {
	FormatVersion      string                    `json:"formatVersion"`
	Name               string                    `json:"name"`
	Namespace          string                    `json:"namespace"`
	Revision           int                       `json:"revision"`
	Info               RevisionState             `json:"info"`
	ChartSummary       *ReleaseSummaryChart      `json:"chartSummary"`
	Phase              string                    `json:"phase"`
	Deleting           bool                      `json:"deleting"`
	WriteFence         string                    `json:"writeFence"`
	Groups             map[string]multipartGroup `json:"groups,omitempty"`
	Predecessor        *multipartPredecessor     `json:"predecessor,omitempty"`
	Deletion           *multipartDeletion        `json:"deletion,omitempty"`
	PromotionCancelled bool                      `json:"promotionCancelled,omitempty"`
}

func newMultipartState(rls *helmrelease.Release) *multipartState {
	state := &multipartState{
		FormatVersion: "v1",
		Info:          revisionStateFromRelease(rls),
		Name:          rls.Name,
		Namespace:     rls.Namespace,
		Phase:         multipartPhasePreparing,
		Revision:      rls.Version,
		WriteFence:    multipartToken(),
	}
	if rls.Chart != nil && rls.Chart.Metadata != nil {
		state.ChartSummary = &ReleaseSummaryChart{
			Name:       rls.Chart.Metadata.Name,
			Version:    rls.Chart.Metadata.Version,
			AppVersion: rls.Chart.Metadata.AppVersion,
		}
	}

	return state
}

type multipartDeletion struct {
	StateUID string                 `json:"stateUID"`
	Cursor   string                 `json:"cursor,omitempty"`
	Target   *multipartDeleteTarget `json:"target,omitempty"`
}

type multipartDeleteTarget struct {
	Name            string `json:"name"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
}

type multipartPredecessor struct {
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
	SHA256          string `json:"sha256"`
}

type multipartGroup struct {
	Generation     string `json:"generation"`
	PartCount      int    `json:"partCount"`
	CompressedSize int    `json:"compressedSize"`
	SHA256         string `json:"sha256"`
}

type multipartArchive struct {
	Chart     *chartv2.Chart               `json:"chart"`
	Resources map[string][]json.RawMessage `json:"resources"`
}

type multipartOrigin struct {
	Reservation bool   `json:"-"`
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Revision    int    `json:"revision"`
}

func decodeMultipartState(obj *storedObject) (*multipartState, error) {
	var state multipartState
	if err := json.Unmarshal(obj.Body, &state); err != nil {
		return nil, fmt.Errorf("%w: decode multipart state %q: %w", ErrReleaseUndecodable, obj.Key, err)
	}

	if state.FormatVersion != "v1" || state.Name == "" || state.Namespace != obj.Namespace || state.Revision <= 0 || obj.Key != multipartStateName(state.Name, state.Revision) || obj.Labels[storageLabelOwner] != multipartOwner || obj.Labels[multipartRoleLabel] != "state" || obj.Labels[storageLabelName] != state.Name || obj.Labels[storageLabelVersion] != fmt.Sprint(state.Revision) || obj.Labels[storageLabelStatus] != state.Info.Status.String() {
		return nil, fmt.Errorf("%w: invalid identity or format of multipart state %q", ErrReleaseUndecodable, obj.Key)
	}

	if state.Deletion != nil && state.Deletion.StateUID != obj.UID {
		return nil, fmt.Errorf("%w: deletion progress belongs to another state instance %q", ErrReleaseUndecodable, obj.Key)
	}

	if state.Deletion != nil && !state.Deleting {
		return nil, fmt.Errorf("%w: deletion progress outside deletion in %q", ErrReleaseUndecodable, obj.Key)
	}

	if state.Deletion != nil && state.Deletion.Cursor != "" && !multipartDeletionName(&state, state.Deletion.Cursor) {
		return nil, fmt.Errorf("%w: invalid deletion cursor in %q", ErrReleaseUndecodable, obj.Key)
	}

	if state.Deletion != nil && state.Deletion.Target != nil {
		target := state.Deletion.Target
		if !multipartDeletionName(&state, target.Name) || target.Name <= state.Deletion.Cursor || target.UID == "" || target.ResourceVersion == "" {
			return nil, fmt.Errorf("%w: invalid deletion target in %q", ErrReleaseUndecodable, obj.Key)
		}
	}

	if state.PromotionCancelled && (state.Predecessor == nil || state.Phase != multipartPhasePreparing) {
		return nil, fmt.Errorf("%w: invalid promotion cancellation in %q", ErrReleaseUndecodable, obj.Key)
	}

	switch state.Phase {
	case multipartPhasePreparing, multipartPhaseAborted:
		if len(state.Groups) != 0 || (state.Phase == multipartPhaseAborted && state.Info.Status != helmreleasecommon.StatusFailed) {
			return nil, fmt.Errorf("%w: invalid unpublished multipart state %q", ErrReleaseUndecodable, obj.Key)
		}
	case multipartPhasePublished:
		if len(state.Groups) != len(multipartGroups) {
			return nil, fmt.Errorf("%w: incomplete group index in multipart state %q", ErrReleaseUndecodable, obj.Key)
		}

		for _, name := range multipartGroups {
			group := state.Groups[name]

			digest, err := hex.DecodeString(group.SHA256)
			if err != nil || len(digest) != sha256.Size || group.PartCount < 1 || group.CompressedSize < 1 || group.PartCount > group.CompressedSize || len(validation.IsDNS1123Label(group.Generation)) != 0 {
				return nil, fmt.Errorf("%w: invalid group %q in multipart state %q", ErrReleaseUndecodable, name, obj.Key)
			}
		}
	default:
		return nil, fmt.Errorf("%w: unknown publication phase %q in multipart state %q", ErrReleaseUndecodable, state.Phase, obj.Key)
	}

	return &state, nil
}

func multipartStubOrigin(rls *helmrelease.Release) (multipartOrigin, error) {
	if rls.Manifest != multipartManifest {
		return multipartOrigin{}, nil
	}

	if rls.Chart == nil || rls.Chart.Metadata == nil {
		return multipartOrigin{}, fmt.Errorf("%w: multipart guard has no chart origin", ErrReleaseUndecodable)
	}

	return decodeMultipartOrigin(rls.Chart.Metadata.Annotations)
}

func newMultipartStub(state *multipartState, obj *storedObject) (*storedObject, error) {
	origin, err := json.Marshal(multipartOrigin{Name: state.Name, Namespace: state.Namespace, Revision: state.Revision})
	if err != nil {
		return nil, fmt.Errorf("encode multipart origin: %w", err)
	}

	meta := &chartv2.Metadata{Annotations: map[string]string{multipartOriginAnnotation: string(origin)}}
	if state.ChartSummary != nil {
		meta.Name, meta.Version, meta.AppVersion = state.ChartSummary.Name, state.ChartSummary.Version, state.ChartSummary.AppVersion
	}

	info := releaseFromRevisionState(state.Info)
	info.Notes = multipartMessage
	info.Annotations = maps.Clone(obj.Annotations)
	rls := &helmrelease.Release{
		Name:      state.Name,
		Namespace: state.Namespace,
		Version:   state.Revision,
		Info:      info,
		Chart:     &chartv2.Chart{Metadata: meta},
		Config:    map[string]any{"__nelm": multipartMessage},
		Manifest:  multipartManifest,
		Labels:    multipartUserLabels(obj.Labels),
	}

	stub, err := newStoredObject(obj.Namespace, rls, storageLabelModifiedAt)
	if err != nil {
		return nil, err
	}

	for _, key := range []string{storageLabelCreatedAt, storageLabelModifiedAt} {
		if value, found := obj.Labels[key]; found {
			stub.Labels[key] = value
		} else {
			delete(stub.Labels, key)
		}
	}

	return stub, nil
}

func splitMultipartRelease(rls *helmrelease.Release) (map[string][]byte, error) {
	resources := revisionResourcesFromRelease(rls)

	archive := multipartArchive{}

	var defaults map[string]any
	if rls.Chart != nil {
		chart := *rls.Chart
		defaults, chart.Values = chart.Values, nil
		archive.Chart = &chart
	}

	if rls.Info.Resources != nil {
		data, err := json.Marshal(rls.Info.Resources)
		if err != nil {
			return nil, fmt.Errorf("encode release resource information: %w", err)
		}

		if err := json.Unmarshal(data, &archive.Resources); err != nil {
			return nil, fmt.Errorf("prepare release resource information: %w", err)
		}
	}

	values := map[string]any{
		"resources": resources,
		"config":    rls.Config,
		"defaults":  defaults,
		"archive":   archive,
	}

	groups := make(map[string][]byte, len(values))
	for _, name := range multipartGroups {
		body, err := encodeMultipartGroup(values[name])
		if err != nil {
			return nil, fmt.Errorf("encode %s: %w", name, err)
		}

		groups[name] = body
	}

	return groups, nil
}

func decodeMultipartGroup(body []byte, descriptor multipartGroup, target any) error {
	if len(body) != descriptor.CompressedSize || fmt.Sprintf("%x", sha256.Sum256(body)) != descriptor.SHA256 {
		return errors.New("compressed group length or sha256 mismatch")
	}

	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("open compressed group: %w", err)
	}
	defer reader.Close()

	decoder := json.NewDecoder(reader)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode group: %w", err)
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("read group trailer: unexpected trailing data")
		}

		return fmt.Errorf("read group trailer: %w", err)
	}

	return nil
}

func decodeMultipartOrigin(annotations map[string]string) (multipartOrigin, error) {
	var origin multipartOrigin
	if err := json.Unmarshal([]byte(annotations[multipartOriginAnnotation]), &origin); err != nil {
		return multipartOrigin{}, fmt.Errorf("%w: decode multipart origin: %w", ErrReleaseUndecodable, err)
	}

	if len(validation.IsDNS1123Subdomain(origin.Name)) != 0 || len(validation.IsDNS1123Label(origin.Namespace)) != 0 || origin.Revision <= 0 {
		return multipartOrigin{}, fmt.Errorf("%w: invalid multipart origin", ErrReleaseUndecodable)
	}

	if phase, found := annotations[multipartHeadPhaseAnnotation]; found {
		if phase != multipartHeadPhasePreparing {
			return multipartOrigin{}, fmt.Errorf("%w: unknown Helm head phase %q", ErrReleaseUndecodable, phase)
		}

		origin.Reservation = true
	}

	return origin, nil
}

func encodeMultipartGroup(value any) ([]byte, error) {
	var buf bytes.Buffer

	writer, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, fmt.Errorf("create group compressor: %w", err)
	}

	if err := json.NewEncoder(writer).Encode(value); err != nil {
		return nil, fmt.Errorf("encode group: %w", err)
	}

	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close group compressor: %w", err)
	}

	return buf.Bytes(), nil
}

func multipartPartName(state *multipartState, group, generation string, index int) string {
	return fmt.Sprintf("nelm.release.v1.%s.v%d.%s.%s.part-%d", state.Name, state.Revision, group, generation, index)
}

func multipartStateName(name string, version int) string {
	return fmt.Sprintf("nelm.release.v1.%s.v%d.state", name, version)
}

func multipartToken() string {
	return strings.ToLower(rand.Text())
}

func multipartUserLabels(labels map[string]string) map[string]string {
	result := withoutSystemLabels(labels)
	delete(result, multipartRoleLabel)
	delete(result, multipartGroupLabel)
	delete(result, multipartGenerationLabel)

	return result
}

func newMultipartHeadReservation(stub *storedObject) (*storedObject, error) {
	release, err := decodeRelease(stub.Body)
	if err != nil {
		return nil, fmt.Errorf("decode Helm projection for reservation: %w", err)
	}

	release.Chart.Metadata.Annotations[multipartHeadPhaseAnnotation] = multipartHeadPhasePreparing

	body, err := encodeRelease(release)
	if err != nil {
		return nil, fmt.Errorf("encode Helm head reservation: %w", err)
	}

	reservation := *stub
	reservation.Body, reservation.UID, reservation.ResourceVersion = body, "", ""

	return &reservation, nil
}

func releaseFromRevisionState(state RevisionState) *helmrelease.Info {
	return &helmrelease.Info{
		Status:        state.Status,
		FirstDeployed: state.FirstDeployed,
		LastDeployed:  state.LastDeployed,
		Deleted:       state.Deleted,
		Description:   state.Description,
	}
}

func revisionResourcesFromRelease(rls *helmrelease.Release) *RevisionResources {
	resources := &RevisionResources{
		ApplyMethod:      rls.ApplyMethod,
		Hooks:            rls.Hooks,
		Manifest:         rls.Manifest,
		Notes:            rls.Info.Notes,
		UnstoredManifest: rls.UnstoredManifest,
	}
	if rls.Chart == nil {
		return resources
	}

	for _, file := range rls.Chart.Files {
		if file.Name != "patches.yaml" {
			continue
		}

		var data []byte
		if len(file.Data) != 0 {
			data = file.Data
		}

		resources.Patches = []RevisionPatchFile{{ChartScope: rls.Chart.Name(), Data: data}}

		break
	}

	return resources
}

func revisionStateFromRelease(rls *helmrelease.Release) RevisionState {
	return RevisionState{
		Deleted:       rls.Info.Deleted,
		Description:   rls.Info.Description,
		FirstDeployed: rls.Info.FirstDeployed,
		LastDeployed:  rls.Info.LastDeployed,
		Status:        rls.Info.Status,
	}
}

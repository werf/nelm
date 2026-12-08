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

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

const (
	multipartChunkKey         = "chunk"
	multipartGroupLabel       = "werf.io/release-group"
	multipartHeadRole         = "multipart-head"
	multipartManifest         = `!!int "This release uses Nelm multipart storage. Manage it with Nelm."`
	multipartMessage          = "This release uses Nelm multipart storage. Manage it with Nelm."
	multipartObjectLimit      = 1 << 20
	multipartOwner            = "nelm"
	multipartPlaceholderLabel = "werf.io/release-placeholder"
	multipartReleaseFileName  = ".nelm/release.json"
	multipartRoleLabel        = "werf.io/release-role"
)

var multipartGroups = []string{"resources", "config", "defaults", "archive"}

type RevisionState struct {
	Status        helmreleasecommon.Status `json:"status"`
	FirstDeployed time.Time                `json:"first_deployed,omitzero"`
	LastDeployed  time.Time                `json:"last_deployed,omitzero"`
	Deleted       time.Time                `json:"deleted,omitzero"`
	Description   string                   `json:"description,omitempty"`
}

type LoadRevisionOptions struct {
	Archive bool
	// CompareDeployed loads resources and config for comparison when the stored revision is deployed.
	CompareDeployed bool
	Config          bool
	Defaults        bool
	// FullForVersions loads all groups for selected revisions needed for rollback or export.
	FullForVersions []int
	Resources       bool
}

// RevisionData is a read projection of a revision. Loaded tells groups that were not read from
// empty ones. An ordinary revision is a single object and always comes whole.
type RevisionData struct {
	Archive          *chartv2.Chart
	ArchiveResources map[string][]runtime.Object
	Chart            *ReleaseSummaryChart
	Config           map[string]any
	Defaults         map[string]any
	Labels           map[string]string
	Loaded           LoadRevisionOptions
	Multipart        bool
	Published        bool
	Resources        *RevisionResources
	Revision         Revision
	State            RevisionState

	ordinary *helmrelease.Release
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

// multipartState is the release metadata and group index parsed from a published Helm head.
type multipartState struct {
	ChartSummary *ReleaseSummaryChart
	Groups       map[string]multipartGroup
	Info         RevisionState
	Name         string
	Namespace    string
	Revision     int
}

func newMultipartState(rls *helmrelease.Release) *multipartState {
	state := &multipartState{
		Info:      revisionStateFromRelease(rls),
		Name:      rls.Name,
		Namespace: rls.Namespace,
		Revision:  rls.Version,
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

type multipartReleaseFile struct {
	FormatVersion string                    `json:"formatVersion"`
	Name          string                    `json:"name"`
	Namespace     string                    `json:"namespace"`
	Revision      int                       `json:"revision"`
	Attempt       string                    `json:"attempt,omitempty"`
	Description   string                    `json:"description,omitempty"`
	Groups        map[string]multipartGroup `json:"groups"`
}

type multipartGroup struct {
	PartCount      int    `json:"partCount"`
	CompressedSize int    `json:"compressedSize"`
	SHA256         string `json:"sha256"`
}

type multipartArchive struct {
	Chart     *chartv2.Chart               `json:"chart"`
	Resources map[string][]json.RawMessage `json:"resources"`
}

// decodeMultipartState parses a published multipart Helm head with its full body. A valid
// placeholder reports ErrReleaseNotFound.
func decodeMultipartState(obj *storedObject) (*multipartState, error) {
	if multipartPlaceholderAttempt(obj) != "" {
		return nil, fmt.Errorf("%w: release head %q is an unpublished multipart placeholder", ErrReleaseNotFound, obj.Key)
	}

	rls, err := decodeStoredObject(obj)
	if err != nil {
		return nil, fmt.Errorf("decode multipart head: %w", err)
	}

	return multipartStateFromRelease(obj, rls)
}

func multipartStateFromRelease(obj *storedObject, rls *helmrelease.Release) (*multipartState, error) {
	if rls.Manifest != multipartManifest || rls.Chart == nil || rls.Chart.Metadata == nil {
		return nil, fmt.Errorf("%w: invalid multipart guard in head %q", ErrReleaseUndecodable, obj.Key)
	}

	meta := rls.Chart.Metadata

	file, err := publishedReleaseFile(obj, revisionFromRelease(rls), rls.Chart.Files)
	if err != nil {
		return nil, fmt.Errorf("verify multipart head: %w", err)
	}

	info := revisionStateFromInfo(rls.Info)
	info.Description = file.Description

	state := &multipartState{
		Groups:    file.Groups,
		Info:      info,
		Name:      rls.Name,
		Namespace: rls.Namespace,
		Revision:  rls.Version,
	}
	if meta.Name != "" || meta.Version != "" || meta.AppVersion != "" {
		state.ChartSummary = &ReleaseSummaryChart{Name: meta.Name, Version: meta.Version, AppVersion: meta.AppVersion}
	}

	return state, nil
}

func multipartPartName(state *multipartState, group string, index int) string {
	return fmt.Sprintf("%s.%s.part-%d", multipartStateName(state.Name, state.Revision), group, index)
}

func newMultipartStub(state *multipartState, obj *storedObject, attempt string) (*storedObject, error) {
	data, err := json.Marshal(multipartReleaseFile{
		Attempt:       attempt,
		Description:   state.Info.Description,
		FormatVersion: "v1",
		Groups:        state.Groups,
		Name:          state.Name,
		Namespace:     state.Namespace,
		Revision:      state.Revision,
	})
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", multipartReleaseFileName, err)
	}

	meta := &chartv2.Metadata{}
	if state.ChartSummary != nil {
		meta.Name, meta.Version, meta.AppVersion = state.ChartSummary.Name, state.ChartSummary.Version, state.ChartSummary.AppVersion
	}

	info := releaseFromRevisionState(state.Info)
	if attempt != "" && !info.Status.IsPending() {
		info.Status = helmreleasecommon.StatusPendingUpgrade
		if state.Revision == 1 {
			info.Status = helmreleasecommon.StatusPendingInstall
		}
	}

	info.Description = multipartMessage
	info.Notes = multipartMessage
	info.Annotations = maps.Clone(obj.Annotations)
	rls := &helmrelease.Release{
		Name:      state.Name,
		Namespace: state.Namespace,
		Version:   state.Revision,
		Info:      info,
		Chart: &chartv2.Chart{
			Metadata: meta,
			Files:    []*chartcommon.File{{Name: multipartReleaseFileName, Data: data}},
		},
		Config:   map[string]any{"__nelm": multipartMessage},
		Manifest: multipartManifest,
		Labels:   multipartUserLabels(obj.Labels),
	}

	stub, err := newStoredObject(obj.Namespace, rls, storageLabelModifiedAt)
	if err != nil {
		return nil, fmt.Errorf("build storage object for Helm projection: %w", err)
	}

	for _, key := range []string{storageLabelCreatedAt, storageLabelModifiedAt} {
		if value, found := obj.Labels[key]; found {
			stub.Labels[key] = value
		} else {
			delete(stub.Labels, key)
		}
	}

	if attempt != "" {
		stub.Labels[multipartPlaceholderLabel] = fmt.Sprintf("%d.%s", state.Revision, attempt)
	} else {
		stub.Labels[multipartRoleLabel] = multipartHeadRole
	}

	return stub, nil
}

func publishedReleaseFile(obj *storedObject, revision Revision, files []*chartcommon.File) (*multipartReleaseFile, error) {
	labels := obj.Labels
	if _, found := labels[multipartPlaceholderLabel]; found {
		if multipartPlaceholderAttempt(obj) == "" {
			return nil, fmt.Errorf("%w: release head %q has an invalid multipart placeholder label", ErrReleaseUndecodable, obj.Key)
		}

		return nil, fmt.Errorf("%w: release head %q is an unpublished multipart placeholder", ErrReleaseNotFound, obj.Key)
	}

	if labels[storageLabelOwner] != storageOwner ||
		labels[multipartRoleLabel] != multipartHeadRole ||
		revision.Namespace != obj.Namespace ||
		revision.Version <= 0 ||
		obj.Key != storageKey(revision.Name, revision.Version) ||
		labels[storageLabelName] != revision.Name ||
		labels[storageLabelVersion] != fmt.Sprint(revision.Version) ||
		labels[storageLabelStatus] != revision.Status {
		return nil, fmt.Errorf("%w: invalid identity or format of multipart head %q", ErrReleaseUndecodable, obj.Key)
	}

	file, err := readMultipartReleaseFile(files)
	if err != nil {
		return nil, fmt.Errorf("read metadata of multipart head %q: %w", obj.Key, err)
	}

	if file.Name != revision.Name || file.Namespace != revision.Namespace || file.Revision != revision.Version {
		return nil, fmt.Errorf("%w: revision %d of release %q is a copied Helm multipart stub without its own payload", ErrReleaseUndecodable, revision.Version, revision.Name)
	}

	if file.Attempt != "" {
		return nil, fmt.Errorf("%w: multipart head %q has the origin of an unpublished attempt", ErrReleaseUndecodable, obj.Key)
	}

	if len(file.Groups) != len(multipartGroups) {
		return nil, fmt.Errorf("%w: unsupported or incomplete group index in multipart head %q", ErrReleaseUndecodable, obj.Key)
	}

	for _, name := range multipartGroups {
		group, found := file.Groups[name]

		digest, err := hex.DecodeString(group.SHA256)
		if !found || err != nil || len(digest) != sha256.Size ||
			group.PartCount < 1 || group.PartCount > group.CompressedSize {
			return nil, fmt.Errorf("%w: invalid group %q in multipart head %q", ErrReleaseUndecodable, name, obj.Key)
		}
	}

	return file, nil
}

func revisionStateFromRelease(rls *helmrelease.Release) RevisionState {
	return revisionStateFromInfo(rls.Info)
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
	decoder.UseNumber()

	if err := decoder.Decode(target); err != nil {
		return errors.New("invalid group JSON")
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("read group trailer: unexpected trailing data")
		}

		return errors.New("invalid group trailer")
	}

	return nil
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

func multipartStateName(name string, version int) string {
	return fmt.Sprintf("nelm.release.v1.%s.v%d", name, version)
}

func multipartToken() string {
	return strings.ToLower(rand.Text())
}

func multipartUserLabels(labels map[string]string) map[string]string {
	result := withoutSystemLabels(labels)
	delete(result, multipartRoleLabel)
	delete(result, multipartGroupLabel)
	delete(result, multipartPlaceholderLabel)

	return result
}

func readMultipartReleaseFile(files []*chartcommon.File) (*multipartReleaseFile, error) {
	var found *chartcommon.File
	for _, f := range files {
		if f == nil || f.Name != multipartReleaseFileName {
			continue
		}

		if found != nil {
			return nil, fmt.Errorf("%w: duplicate %s in multipart head", ErrReleaseUndecodable, multipartReleaseFileName)
		}

		found = f
	}

	if found == nil {
		return nil, fmt.Errorf("%w: missing %s in multipart head", ErrReleaseUndecodable, multipartReleaseFileName)
	}

	var file multipartReleaseFile
	if err := json.Unmarshal(found.Data, &file); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %w", ErrReleaseUndecodable, multipartReleaseFileName, err)
	}

	if file.FormatVersion != "v1" {
		return nil, fmt.Errorf("%w: unsupported %s format version %q", ErrReleaseUndecodable, multipartReleaseFileName, file.FormatVersion)
	}

	if len(validation.IsDNS1123Subdomain(file.Name)) != 0 || len(validation.IsDNS1123Label(file.Namespace)) != 0 || file.Revision <= 0 {
		return nil, fmt.Errorf("%w: invalid multipart origin", ErrReleaseUndecodable)
	}

	return &file, nil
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

	if file, found := lo.Find(rls.Chart.Files, func(file *chartcommon.File) bool {
		return file != nil && file.Name == "patches.yaml"
	}); found {
		resources.Patches = []RevisionPatchFile{{ChartScope: rls.Chart.Name(), Data: file.Data}}
	}

	return resources
}

func revisionStateFromInfo(info *helmrelease.Info) RevisionState {
	return RevisionState{
		Deleted:       info.Deleted,
		Description:   info.Description,
		FirstDeployed: info.FirstDeployed,
		LastDeployed:  info.LastDeployed,
		Status:        info.Status,
	}
}

func validateMultipartUserLabels(labels map[string]string) error {
	for _, key := range []string{multipartRoleLabel, multipartGroupLabel, multipartPlaceholderLabel} {
		if _, found := labels[key]; found {
			return fmt.Errorf("release label %q conflicts with multipart storage metadata", key)
		}
	}

	return nil
}

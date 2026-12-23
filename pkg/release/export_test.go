package release

import "context"

var (
	// Aliases for tests of this package and of other packages.
	NewReleaseFromAccessor = newReleaseFromAccessor
	ReleaseToResourceSpecs = releaseToResourceSpecs
)

func (r *Release) Data(ctx context.Context, opts LoadRevisionOptions) (*RevisionData, error) {
	return r.data(ctx, opts, r.loadRevision)
}

package kube

import "time"

// restrictedClientForbiddenDelay delays the Forbidden list responses of the
// restricted fake client. The status watcher (cli-utils) loses the Forbidden
// error when it arrives before the watcher has finished starting:
// ObjectStatusReporter.Start then returns "reporter failed to start: event
// funnel closed", or startInformerWithRetry sends an error event with a nil
// error that overwrites the collector's error. A real API server never answers
// that fast. Drop the delay once cli-utils fixes both races.
const restrictedClientForbiddenDelay = 100 * time.Millisecond

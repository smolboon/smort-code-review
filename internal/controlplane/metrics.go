// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package controlplane

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// Metrics tracks thread-safe operational counters for the control-plane server.
type Metrics struct {
	WebhooksTotal               atomic.Int64
	WebhooksRejectedTotal       atomic.Int64
	DeliveriesDeduplicatedTotal atomic.Int64
	JobsDispatchedTotal         atomic.Int64
	JobsFailedTotal             atomic.Int64
	JobsCompletedTotal          atomic.Int64

	startedAt time.Time
}

// NewMetrics initializes a Metrics instance anchored at the current time.
func NewMetrics() *Metrics {
	return &Metrics{startedAt: time.Now()}
}

// UptimeSeconds returns elapsed seconds since server startup.
func (m *Metrics) UptimeSeconds() float64 {
	if m == nil || m.startedAt.IsZero() {
		return 0
	}
	secs := time.Since(m.startedAt).Seconds()
	if secs < 0 {
		return 0
	}
	return secs
}

// FormatPrometheus renders counters and uptime in Prometheus text exposition format 0.0.4.
func (m *Metrics) FormatPrometheus() string {
	var b strings.Builder
	writeCounter := func(name, help string, val int64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, val)
	}
	writeCounter("smort_webhooks_total", "Total GitHub webhook requests received.", m.WebhooksTotal.Load())
	writeCounter("smort_webhooks_rejected_total", "Total GitHub webhook requests rejected.", m.WebhooksRejectedTotal.Load())
	writeCounter("smort_deliveries_deduplicated_total", "Total duplicate GitHub webhook deliveries ignored.", m.DeliveriesDeduplicatedTotal.Load())
	writeCounter("smort_jobs_dispatched_total", "Total worker jobs dispatched.", m.JobsDispatchedTotal.Load())
	writeCounter("smort_jobs_failed_total", "Total worker job dispatches or executions that failed.", m.JobsFailedTotal.Load())
	writeCounter("smort_jobs_completed_total", "Total worker jobs completed successfully.", m.JobsCompletedTotal.Load())
	fmt.Fprintf(&b, "# HELP smort_server_uptime_seconds Seconds elapsed since control-plane server startup.\n# TYPE smort_server_uptime_seconds gauge\nsmort_server_uptime_seconds %.3f\n", m.UptimeSeconds())
	return b.String()
}

package metrics

import (
	"context"
	"sync"
)

// Fixed buckets only. Tenant IDs, caller IDs, errors and trace IDs must never
// become keys in a process-lifetime accumulator.
type InvocationTotals struct {
	Calls      uint64  `json:"calls"`
	Failed     uint64  `json:"failed"`
	LatencyMS  float64 `json:"latency_ms_total"`
	Aggregated uint64  `json:"aggregated"`
}
type InvocationAccumulator struct {
	mu     sync.Mutex
	totals map[string]InvocationTotals
}

var ProcessInvocations = &InvocationAccumulator{}

func invocationGroup(id string) string {
	switch id {
	case "com.corex.iam.authorization_baseline.service_read":
		return "authorization_baseline"
	case "com.corex.iam.identity_context.service_read":
		return "identity_context"
	case "com.corex.runtime.taskqueue.service_consume":
		return "taskqueue"
	default:
		return "other"
	}
}
func (m *InvocationAccumulator) update(id string, fn func(*InvocationTotals)) {
	key := invocationGroup(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.totals == nil {
		m.totals = make(map[string]InvocationTotals)
	}
	t := m.totals[key]
	fn(&t)
	m.totals[key] = t
}
func (m *InvocationAccumulator) Counter(_ context.Context, name string, _ float64, attrs map[string]string) {
	if name != MetricCapabilityInvokeTotal {
		return
	}
	m.update(attrs[LabelCapabilityID], func(t *InvocationTotals) {
		t.Calls++
		if attrs[LabelResult] == ResultFailed {
			t.Failed++
		}
	})
}
func (m *InvocationAccumulator) Histogram(_ context.Context, name string, v float64, attrs map[string]string) {
	if name == MetricCapabilityInvokeLatencyMS {
		m.update(attrs[LabelCapabilityID], func(t *InvocationTotals) { t.LatencyMS += v })
	}
}
func (m *InvocationAccumulator) Aggregated(id string) {
	m.update(id, func(t *InvocationTotals) { t.Aggregated++ })
}
func (m *InvocationAccumulator) Snapshot() map[string]InvocationTotals {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]InvocationTotals, len(m.totals))
	for k, v := range m.totals {
		out[k] = v
	}
	return out
}

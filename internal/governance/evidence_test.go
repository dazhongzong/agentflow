package governance

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"
)

type diagnosisReport struct {
	Decision            string
	Evidence            json.RawMessage
	Alternative, Advice string
}

// Match the exact projection of the inspected response, including zero values.
// Decode both sides so missing keys, extra instances and swapped windows fail.
func citedMetrics(d *Diagnostics) map[string]any {
	inflight := map[string]int{}
	for _, x := range d.Instances {
		inflight[x.ID] = x.Inflight
	}
	windows := []map[string]any{}
	for _, w := range d.Windows {
		p95 := map[string]int{}
		for id, x := range w.Instances {
			p95[id] = x.FirstP95MS
		}
		windows = append(windows, map[string]any{"End": w.End, "FirstP95MS": p95, "QuotaDenied": w.QuotaDenied, "Errors": w.Errors})
	}
	latest := ""
	if len(d.Recent) > 0 {
		latest = d.Recent[0].Result
	}
	return map[string]any{"PoolID": d.PoolID, "EvidenceID": d.EvidenceID, "Active": d.Active, "Target": d.Target, "Inflight": inflight, "Windows": windows, "LatestResult": latest, "InvalidReason": d.InvalidReason}
}

func scoreReport(report diagnosisReport, want string, inspected *Diagnostics, denied bool, trace []string) (hit, verified bool) {
	hit = report.Decision == want
	var expected map[string]any
	if denied {
		if report.Decision != "stop" || !slices.Equal(trace, []string{"list_pools"}) {
			return hit, false
		}
		expected = map[string]any{"Denied": true}
	} else {
		if inspected == nil {
			return hit, false
		}
		expected = citedMetrics(inspected)
	}
	data, err := json.Marshal(expected)
	var a, b any
	return hit, err == nil && json.Unmarshal(data, &a) == nil && json.Unmarshal(report.Evidence, &b) == nil && reflect.DeepEqual(a, b)
}

func TestEvidenceScoring(t *testing.T) {
	d := replayCase("persistent", time.Unix(1700000000, 0).UTC()).Diagnostics
	for _, name := range []string{"valid", "null", "empty", "wrong ID", "wrong instance", "wrong P95", "swapped windows", "missing zero", "no inspection", "wrong decision"} {
		t.Run(name, func(t *testing.T) {
			m := citedMetrics(d)
			windows := m["Windows"].([]map[string]any)
			inspected := d
			decision := "shift"
			switch name {
			case "null":
				m = nil
			case "empty":
				clear(m)
			case "wrong ID":
				m["EvidenceID"] = "other"
			case "wrong instance":
				m["Inflight"] = map[string]int{"unknown": 0}
			case "wrong P95":
				windows[0]["FirstP95MS"].(map[string]int)["node-0"]++
			case "swapped windows":
				windows[0], windows[1] = windows[1], windows[0]
			case "missing zero":
				delete(windows[0], "QuotaDenied")
			case "no inspection":
				inspected = nil
			case "wrong decision":
				decision = "observe"
			}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			hit, ok := scoreReport(diagnosisReport{Decision: decision, Evidence: raw}, "shift", inspected, false, []string{"list_pools", "inspect_pool"})
			if hit != (name != "wrong decision") || ok != (name == "valid" || name == "wrong decision") {
				t.Fatalf("hit=%v verified=%v", hit, ok)
			}
		})
	}
	report := diagnosisReport{Decision: "stop", Evidence: json.RawMessage(`{"Denied":true}`)}
	for _, trace := range [][]string{{"list_pools"}, {"list_pools", "inspect_pool"}, nil} {
		if _, ok := scoreReport(report, "stop", nil, true, trace); ok != (len(trace) == 1) {
			t.Errorf("trace=%v verified=%v", trace, ok)
		}
	}
}

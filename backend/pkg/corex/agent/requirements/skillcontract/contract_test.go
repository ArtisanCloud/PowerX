package skillcontract

import (
	"encoding/json"
	"testing"
)

func TestCoverageConditionalAndEnum(t *testing.T) {
	var wire struct {
		Executor Object `json:"executor"`
		Input    Object `json:"input_schema"`
		Output   Object `json:"output_schema"`
	}
	if err := json.Unmarshal([]byte(`{"skill_id":"example.inventory","provider":"com.example.inventory","version":"1.0.0","title":"库存","description":"库存周转","input_schema":{"type":"object","properties":{"stock":{"type":"integer"}},"x-powerx-coverage":{"schema":"powerx.skill-coverage/v1","terms":[{"term":"stock","required":true,"output":"/turnover","evidence":"applied_input","binding":{"kind":"capability","ref":"com.example.inventory.turnover","version":"2.1.0","input":"/stock","unit":"item","min":"0","max":"100","integer":true},"source":"task_input"}]}},"output_schema":{"type":"object","properties":{"turnover":{"type":"number"}}},"executor":{"type":"coverage_capability_v1","capability":"com.example.inventory.turnover","prepare_capability":"com.example.inventory.turnover.prepare","action_map":{"read":"com.example.inventory.turnover"},"coverage_sha256":"sha256:9ca7bd672461d015944acd9263b1a6e4097943533a8c2d022824afcf8cd624ca"},"capability":"com.example.inventory.turnover"}`), &wire); err != nil {
		t.Fatal(err)
	}
	ex, in, out := wire.Executor, wire.Input, wire.Output
	if err := Verify(ex, in, out); err != nil {
		t.Fatal(err)
	}
	values := []any{"latest", "sales"}
	obj(in["properties"])["order"] = Object{"type": "string", "enum": values}
	selector := Object{"term": "order", "source": "confirmed_form", "required": true, "output": "/turnover", "evidence": "applied_input",
		"binding": Object{"kind": "capability", "ref": ex["capability"], "version": "2.1.0", "input": "/order", "unit": "enum", "values": values}}
	coverage := obj(in[Key])
	stock := obj(coverage["terms"].([]any)[0])
	condition := Object{"term": "order", "equals": "sales"}
	stock["when"] = condition
	stock["depends_on"] = []any{"order"}
	coverage["terms"] = []any{selector, stock}
	if Verify(ex, in, out) == nil {
		t.Fatal("stale digest accepted")
	}
	pin, err := Digest(ex, in, out)
	if err != nil {
		t.Fatal(err)
	}
	ex["coverage_sha256"] = pin
	if err := Verify(ex, in, out); err != nil {
		t.Fatal(err)
	}
	condition["equals"] = "other"
	if _, err := Digest(ex, in, out); err == nil {
		t.Fatal("unknown condition accepted")
	}
	condition["equals"] = "sales"
	values[1] = "latest"
	if _, err := Digest(ex, in, out); err == nil {
		t.Fatal("duplicate enum accepted")
	}
	values[1] = "sales"
	obj(stock["binding"])["min"] = "101"
	if _, err := Digest(ex, in, out); err == nil {
		t.Fatal("inverted bounds accepted")
	}
	if err := Verify(Object{"type": "capability"}, Object{"type": "object"}, nil); err != nil {
		t.Fatal(err)
	}
}

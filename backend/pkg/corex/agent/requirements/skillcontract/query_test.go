package skillcontract

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestQueryPolicy(t *testing.T) {
	base := `{"schema":"powerx.query-policy/v1","skill":"sample.info","version":"1.0.0","target":"sample.read","scope":"authorized","mode":"exact","input":"code","order":[],"filters":["code:eq"],"output":["result"],"maximum_length":16}`
	parse := func(raw, pin string) (QueryPolicy, error) {
		return ParseQuery([]byte(raw), fmt.Sprintf("%x", sha256.Sum256([]byte(pin))), "sample.info", "1.0.0", "sample.read")
	}
	p, err := parse(base, base)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{
		{`"schema"`, `"url":"test","schema"`}, {`"input"`, `"input":"other","input"`}, {`"scope"`, `"Scope"`},
		{"sample.read", "other.read"}, {"1.0.0", "1.0.1"}, {"authorized", "all"}, {"code:eq", "code:like"}, {`"result"`, `"result","result"`},
		{`"order":[]`, `"order":null`}, {`"mode"`, `"maximum":0,"mode"`},
	} {
		v := strings.Replace(base, tc[0], tc[1], 1)
		if _, err := parse(v, v); err == nil {
			t.Fatal(tc)
		}
	}
	if _, err := parse(base, base+" "); err == nil {
		t.Fatal("digest")
	}
	var in, out Object
	if json.Unmarshal([]byte(`{"type":"object","additionalProperties":false,"required":["code"],"properties":{"code":{"type":"string","minLength":1,"maxLength":16}}}`), &in) != nil ||
		json.Unmarshal([]byte(`{"type":"object","additionalProperties":false,"required":["result"],"properties":{"result":{"type":"string"}}}`), &out) != nil {
		t.Fatal("schema")
	}
	if err := p.VerifySchemas(in, out); err != nil {
		t.Fatal(err)
	}
	delete(out, "required")
	if p.VerifySchemas(in, out) == nil {
		t.Fatal("required")
	}
}

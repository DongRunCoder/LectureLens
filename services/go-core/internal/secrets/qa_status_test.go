package secrets

import (
	"encoding/json"
	"testing"
)

func TestStatusKeepsReuseOptOuts(t *testing.T) {
	v := NewVault()
	for _, disabled := range []bool{true, false} {
		v.Apply(Patch{SiliconFlowReuseDisabled: &disabled, BailianASRReuseDisabled: &disabled})
		raw, err := json.Marshal(v.Status())
		if err != nil {
			t.Fatal(err)
		}
		var status map[string]any
		if err := json.Unmarshal(raw, &status); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"siliconflow_reuse_disabled", "bailian_asr_reuse_disabled"} {
			if status[field] != disabled {
				t.Errorf("%s = %v, want %v", field, status[field], disabled)
			}
		}
	}
}

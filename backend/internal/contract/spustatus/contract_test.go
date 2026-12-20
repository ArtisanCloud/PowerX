package spustatus

import "testing"

func TestSPUStatusNeedsOriginalCode(t *testing.T) {
	const code = "PX-DEMO-001"
	for _, text := range []string{"请查 " + code + " 当前状态", "商品" + code + "的状态", "【" + code + "】？", code + "0，改查“" + code + "”"} {
		if !Mentioned(text, code) {
			t.Errorf("missing exact code in %q", text)
		}
	}
	for _, text := range []string{"", "商品什么状态", "ABC-" + code, code + "0", code + ".2", "px-demo-001", code + "_suffix", code + "-B", code + "９"} {
		if Mentioned(text, code) {
			t.Errorf("unexpected partial code in %q", text)
		}
	}
}

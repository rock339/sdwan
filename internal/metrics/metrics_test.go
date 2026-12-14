package metrics

import (
	"bytes"
	"strings"
	"testing"
)

func TestWriteSorted(t *testing.T) {
	var buf bytes.Buffer
	Write(&buf, map[string]float64{"b_total": 2, "a_total": 1})
	out := buf.String()
	if !strings.Contains(out, "# TYPE a_total gauge\na_total 1\n") {
		t.Fatalf("缺少 a_total:\n%s", out)
	}
	if strings.Index(out, "a_total") > strings.Index(out, "b_total") {
		t.Fatalf("未按名称排序:\n%s", out)
	}
}

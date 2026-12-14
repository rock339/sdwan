// Package metrics 输出最小 Prometheus 文本格式（无第三方依赖）。
package metrics

import (
	"fmt"
	"io"
	"sort"
)

// Write 按名称排序输出指标，统一以 gauge 类型暴露（计数器由调用方给累计值）。
func Write(w io.Writer, samples map[string]float64) {
	names := make([]string, 0, len(samples))
	for name := range samples {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		_, _ = fmt.Fprintf(w, "# TYPE %s gauge\n%s %g\n", name, name, samples[name])
	}
}

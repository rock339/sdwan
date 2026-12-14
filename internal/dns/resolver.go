package dns

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"sort"
	"strings"

	"sdwan/internal/proto"
)

// ErrNotFound 表示本地域与上游都没有记录。
var ErrNotFound = errors.New("dns: name not found")

type resolver struct {
	zone     Zone
	upstream []netip.Addr
}

// NewResolver 构造解析器：先查本地虚拟域，未命中再走上游（本期上游仅保留配置位）。
func NewResolver(z Zone, upstream []netip.Addr) Resolver {
	return &resolver{zone: z, upstream: append([]netip.Addr(nil), upstream...)}
}

func (r *resolver) Resolve(ctx context.Context, q Query) (Answer, error) {
	if err := ctx.Err(); err != nil {
		return Answer{}, err
	}
	if r.zone != nil {
		if addrs, ok := r.zone.Lookup(q.Name); ok {
			return Answer{Addrs: addrs, TTL: 60}, nil
		}
	}
	return Answer{}, ErrNotFound
}

type zone struct {
	names map[string][]netip.Addr
}

// NewZone 用 netmap 记录构造只读虚拟域；名称大小写不敏感，末尾点被忽略。
func NewZone(records []proto.DNSRecord) Zone {
	names := make(map[string][]netip.Addr, len(records))
	for _, rec := range records {
		key := normalize(rec.Name)
		if key == "" {
			continue
		}
		names[key] = append(names[key], rec.Addrs...)
	}
	return &zone{names: names}
}

func (z *zone) Lookup(name string) ([]netip.Addr, bool) {
	addrs, ok := z.names[normalize(name)]
	if !ok {
		return nil, false
	}
	return append([]netip.Addr(nil), addrs...), true
}

// WriteHosts 把虚拟域记录写成 hosts 片段，交给 systemd-resolved（/etc/hosts）
// 或 dnsmasq（addn-hosts）加载。输出按名称排序，便于 diff。
func WriteHosts(w io.Writer, records []proto.DNSRecord) error {
	sorted := append([]proto.DNSRecord(nil), records...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

	for _, rec := range sorted {
		name := strings.TrimSpace(rec.Name)
		if name == "" || len(rec.Addrs) == 0 {
			continue
		}
		parts := make([]string, 0, len(rec.Addrs))
		for _, a := range rec.Addrs {
			parts = append(parts, a.String())
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\n", strings.Join(parts, " "), normalize(name)); err != nil {
			return err
		}
	}
	return nil
}

func normalize(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

//go:build linux && !android && !openwrt

package platform

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

type cmdCall struct {
	name string
	args []string
}

// stubCommands 用桩替换系统命令，返回记录到的调用与 stdout 替换值。
func stubCommands(t *testing.T, stdout map[string][]byte, failOn []string) *[]cmdCall {
	t.Helper()

	var calls []cmdCall
	old := commandRunner
	commandRunner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, cmdCall{name: name, args: args})
		key := name + " " + strings.Join(args, " ")
		for _, f := range failOn {
			if strings.Contains(key, f) {
				return nil, errors.New("stub failure")
			}
		}
		if out, ok := stdout[name]; ok {
			return out, nil
		}
		return nil, nil
	}
	t.Cleanup(func() { commandRunner = old })
	return &calls
}

func TestConfigureTunCommands(t *testing.T) {
	calls := stubCommands(t, nil, nil)

	err := configureTun(context.Background(), "sdwan0", []string{"10.0.0.1/32", "fd00::1/128"}, 1240)
	if err != nil {
		t.Fatalf("configureTun: %v", err)
	}
	if len(*calls) != 4 {
		t.Fatalf("命令数 = %d, want 4: %+v", len(*calls), *calls)
	}
	if got := strings.Join((*calls)[0].args, " "); got != "addr add 10.0.0.1/32 dev sdwan0" {
		t.Fatalf("第一条命令 = %q", got)
	}
	if got := strings.Join((*calls)[2].args, " "); got != "link set dev sdwan0 mtu 1240" {
		t.Fatalf("MTU 命令 = %q", got)
	}
	if got := strings.Join((*calls)[3].args, " "); got != "link set dev sdwan0 up" {
		t.Fatalf("up 命令 = %q", got)
	}
}

func TestConfigureTunPropagatesError(t *testing.T) {
	stubCommands(t, nil, []string{"addr add"})
	if err := configureTun(context.Background(), "sdwan0", []string{"10.0.0.1/32"}, 1240); err == nil {
		t.Fatal("配置失败应返回错误")
	}
}

func TestRouteManagerCommands(t *testing.T) {
	calls := stubCommands(t, map[string][]byte{
		"ip": []byte("2: sdwan0    inet 10.0.0.1/32 scope global sdwan0\n" +
			"2: sdwan0    inet6 fd00::1/128 scope global\n"),
	}, nil)

	rm := NewRouteManager()
	ctx := context.Background()
	r := Route{Dst: netip.MustParsePrefix("192.168.9.0/24"), Via: netip.MustParseAddr("10.0.0.1"), Table: 100, Metric: 50}

	if err := rm.Add(ctx, r); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := rm.Delete(ctx, r); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := rm.Replace(ctx, []Route{r}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if err := rm.SetMTU(ctx, "sdwan0", 1240); err != nil {
		t.Fatalf("SetMTU: %v", err)
	}

	want := []string{
		"route add 192.168.9.0/24 via 10.0.0.1 table 100 metric 50",
		"route del 192.168.9.0/24 via 10.0.0.1 table 100 metric 50",
		"route replace 192.168.9.0/24 via 10.0.0.1 table 100 metric 50",
		"link set dev sdwan0 mtu 1240",
	}
	if len(*calls) != len(want) {
		t.Fatalf("命令数 = %d, want %d", len(*calls), len(want))
	}
	for i, w := range want {
		if got := strings.Join((*calls)[i].args, " "); got != w {
			t.Fatalf("命令 %d = %q, want %q", i, got, w)
		}
	}

	addrs, err := rm.InterfaceAddrs(ctx, "sdwan0")
	if err != nil {
		t.Fatalf("InterfaceAddrs: %v", err)
	}
	if len(addrs) != 2 || addrs[0].String() != "10.0.0.1/32" || addrs[1].String() != "fd00::1/128" {
		t.Fatalf("地址 = %v", addrs)
	}
}

func TestParseInterfaceAddrsRejectsGarbage(t *testing.T) {
	if _, err := parseInterfaceAddrs("2: sdwan0 inet not-an-addr"); err == nil {
		t.Fatal("非法地址应报错")
	}
}

func TestSetAddrsAddsAndDeletes(t *testing.T) {
	calls := stubCommands(t, map[string][]byte{
		"ip": []byte("2: sdwan0    inet 10.0.0.1/32 scope global sdwan0\n"),
	}, nil)

	err := NewAddrManager().SetAddrs(context.Background(), "sdwan0",
		[]netip.Prefix{netip.MustParsePrefix("10.0.0.1/32"), netip.MustParsePrefix("fd00::1/128")})
	if err != nil {
		t.Fatalf("SetAddrs: %v", err)
	}

	var ops []string
	for _, c := range *calls {
		if len(c.args) > 1 && (c.args[0] == "addr") {
			ops = append(ops, strings.Join(c.args, " "))
		}
	}
	want := []string{
		"addr add fd00::1/128 dev sdwan0",
	}
	if len(ops) != len(want) || ops[0] != want[0] {
		t.Fatalf("地址操作 = %v, want %v", ops, want)
	}
}

func TestSetAddrsRollsBackOnFailure(t *testing.T) {
	calls := stubCommands(t, map[string][]byte{
		"ip": []byte("2: sdwan0    inet 10.0.0.9/32 scope global sdwan0\n"),
	}, []string{"addr del"})

	err := NewAddrManager().SetAddrs(context.Background(), "sdwan0",
		[]netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")})
	if err == nil {
		t.Fatal("删除失败应返回错误")
	}

	// 回滚：新增的 10.0.0.1 应被删掉。
	found := false
	for _, c := range *calls {
		if len(c.args) >= 3 && c.args[0] == "addr" && c.args[1] == "del" && c.args[2] == "10.0.0.1/32" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未执行回滚: %+v", *calls)
	}
}

package main

import (
	"strings"
	"testing"
)

func TestParseNetcheckJSON(t *testing.T) {
	// Dạng JSON của `tailscale netcheck --format=json` (opt.Bool là chuỗi "true"/"false"/"").
	js := `{"UDP":true,"IPv4":true,"MappingVariesByDestIP":"true","UPnP":"false","PMP":"false","PCP":"false","PreferredDERP":13,"GlobalV4":"113.161.1.2:41641"}`
	d, ok := parseNetcheck([]byte(js))
	if !ok || !d.UDP || !d.HardNAT || len(d.PortMap) != 0 || d.PublicIP != "113.161.1.2" {
		t.Fatalf("%+v", d)
	}
	d.LANIP = "192.168.1.10"
	d.explain()
	if !strings.Contains(d.Advice, "41641") || !strings.Contains(d.Advice, "192.168.1.10") || !strings.Contains(d.Verdict, "NAT khó") {
		t.Fatalf("lời khuyên sai: %s / %s", d.Verdict, d.Advice)
	}
}

func TestParseNetcheckText(t *testing.T) {
	txt := `
Report:
	* Time: 2026-12-03T08:00:00Z
	* UDP: true
	* IPv4: yes, 113.161.1.2:5678
	* IPv6: no, but OS has support
	* MappingVariesByDestIP: false
	* PortMapping: UPnP, NAT-PMP
	* Nearest DERP: Singapore
`
	d, ok := parseNetcheck([]byte(txt))
	if !ok || !d.UDP || d.HardNAT || len(d.PortMap) != 2 || d.PublicIP != "113.161.1.2" || d.NearDERP != "Singapore" {
		t.Fatalf("%+v", d)
	}
	d.explain()
	if !strings.Contains(d.Verdict, "thuận lợi") || !strings.Contains(d.Advice, "thiết bị") {
		t.Fatalf("phía máy tính dễ thì phải chỉ ra chỗ khó ở thiết bị: %s / %s", d.Verdict, d.Advice)
	}
}

func TestTSVersion(t *testing.T) {
	for v, want := range map[string]bool{"1.84.3": false, "1.86.0": true, "1.90.6-t1234": true, "2.0.0": true, "": true} {
		if tsAtLeast(v, 1, 86) != want {
			t.Errorf("%q", v)
		}
	}
}

func TestNetcheckNoUDPAndWarp(t *testing.T) {
	d, _ := parseNetcheck([]byte(`{"UDP":false}`))
	d.explain()
	if !strings.Contains(d.Verdict, "chặn UDP") {
		t.Fatal(d.Verdict)
	}
	d, _ = parseNetcheck([]byte(`{"UDP":true,"MappingVariesByDestIP":"true","GlobalV4":"104.28.200.1:1234"}`))
	d.explain()
	if !strings.Contains(d.Verdict, "WARP") {
		t.Fatal(d.Verdict)
	}
}

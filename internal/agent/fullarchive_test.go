package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func gzBytes(b string) string {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write([]byte(b))
	gz.Close()
	return buf.String()
}

func TestCheckFull(t *testing.T) {
	m, _ := json.Marshal(fullManifest{Format: fullFormat, Sites: []spec.FullSite{{Domain: "a.com", User: "kp1"}},
		Compose: []fullCompose{{Domain: "a.com", Volumes: []fullVolume{{Name: "kp_a_com_db", Key: "db"}}}}})
	site := gzBytes("files")
	write := func(name string, parts ...string) string {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for i := 0; i < len(parts); i += 2 {
			tw.WriteHeader(&tar.Header{Name: parts[i], Mode: 0o600, Size: int64(len(parts[i+1])), Typeflag: tar.TypeReg})
			tw.Write([]byte(parts[i+1]))
		}
		tw.Close()
		p := filepath.Join(t.TempDir(), name)
		body := buf.Bytes()
		if strings.HasSuffix(name, ".gz") {
			body = []byte(gzBytes(buf.String()))
		}
		os.WriteFile(p, body, 0o600)
		return p
	}
	e := NewExecutor(OSInfo{ID: "ubuntu"}, false, func(string) {})
	check := func(p string) error { _, err := e.checkFull(context.Background(), p); return err }

	parts := []string{"manifest.json", string(m), "sites/a.com.tar.gz", site, "volumes/kp_a_com_db.tar.gz", site}
	good := write("a.tar.gz", parts...)
	if err := check(good); err != nil {
		t.Fatal(err)
	}
	if err := check(write("old.tar", parts...)); err != nil { // before 0.31
		t.Fatal(err)
	}
	if err := check(write("b.tar.gz", parts[:4]...)); err == nil || !strings.Contains(err.Error(), "volumes/kp_a_com_db.tar.gz is missing") {
		t.Errorf("incomplete backup accepted: %v", err)
	}
	if err := check(write("c.tar.gz", "manifest.json", string(m), "sites/a.com.tar.gz", site[:len(site)-4], "volumes/kp_a_com_db.tar.gz", site)); err == nil {
		t.Error("damaged part accepted")
	}
	if err := check(write("d.tar.gz", "other.txt", "x")); err == nil {
		t.Error("foreign archive accepted")
	}
	b, _ := os.ReadFile(good)
	cut := filepath.Join(t.TempDir(), "cut.tar.gz")
	os.WriteFile(cut, b[:len(b)-6], 0o600) // only the checksum is cut off
	if err := check(cut); err == nil {
		t.Error("truncated backup accepted")
	}
}

func TestManifestVolume(t *testing.T) {
	m := &fullManifest{Compose: []fullCompose{{Domain: "a.com", Volumes: []fullVolume{
		{Name: spec.ComposeProject("a.com") + "_db", Key: "db"}, {Name: "other_db", Key: "db"}}}}}
	if d, _, ok := manifestVolume(m, volumeMember(spec.ComposeProject("a.com")+"_db")); !ok || d != "a.com" {
		t.Error("own volume refused")
	}
	if _, _, ok := manifestVolume(m, volumeMember("other_db")); ok {
		t.Error("a volume of another project accepted")
	}
}

func TestTuningIsRestorable(t *testing.T) {
	n := 0
	for _, g := range tuningGlobs() {
		p := strings.ReplaceAll(g, "*", "8.3")
		if !isTuning(p) {
			t.Errorf("%s not recognised", p)
		}
		n++
	}
	if n == 0 || isTuning("/etc/passwd") {
		t.Error("wrong tuning files")
	}
}

func TestSavePanelDataName(t *testing.T) {
	e := NewExecutor(OSInfo{ID: "ubuntu"}, true, func(string) {})
	if _, err := e.savePanelData("panel/panel_20261208-101010.tar.gz", nil); err != nil {
		t.Error(err)
	}
	for _, n := range []string{"panel/../x.tar.gz", "panel/panel_1.tar.gz", "/etc/passwd"} {
		if _, err := e.savePanelData(n, nil); err == nil {
			t.Errorf("accepted %q", n)
		}
	}
}

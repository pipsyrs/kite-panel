package agent

import (
	"bytes"
	"context"
	"os"
	"testing"
)

func TestFolderSizes(t *testing.T) {
	dir, server, site := sandbox(t)
	base := dir + "/www/wwwroot/a.example.com"
	for p, n := range map[string]int{"/app/a": 1000, "/app/deep/er/b": 500, "/app/.hidden/c": 24, "/top.txt": 9999} {
		_ = os.MkdirAll(base+p[:bytes.LastIndexByte([]byte(p), '/')], 0o755)
		if err := os.WriteFile(base+p, make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Mkdir(base+"/empty", 0o755)
	// Neither a second name nor links out of the website add anything.
	_ = os.Link(base+"/app/a", base+"/app/again")
	_ = os.Symlink(dir+"/etc-secret", base+"/app/secret")
	_ = os.Symlink(dir, base+"/out")
	sizes := func(q fsReq) map[string]folderSize {
		t.Helper()
		out, err := call(t, fsSizes, q)
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)["sizes"].(map[string]folderSize)
	}
	got := sizes(fsReq{Scope: site, Path: "/"})
	if len(got) != 2 || got["app"] != (folderSize{Size: 1524}) || got["empty"] != (folderSize{}) {
		t.Errorf("sizes = %+v", got)
	}
	if got := sizes(fsReq{Scope: server, Path: "/www"}); got["wwwroot"].Size != 1524+9999 {
		t.Errorf("server sizes = %+v", got)
	}
	if _, err := call(t, fsSizes, fsReq{Scope: site, Path: "/out"}); err == nil {
		t.Error("counted a folder outside the website")
	}
	root, err := openScope(site)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out, err := fsSizes(ctx, root, fsReq{Scope: site, Path: "/"}); err != nil || len(out.(map[string]any)["sizes"].(map[string]folderSize)) != 0 {
		t.Errorf("out of time: %v %v", out, err)
	}
}

func TestFolderSizesSkipKernelFolders(t *testing.T) {
	root, err := os.OpenRoot("/")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, ok := diskOf(root, "proc"); ok {
		t.Error("/proc counts as a disk")
	}
}

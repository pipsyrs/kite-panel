package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func backupSandbox(t *testing.T) string {
	old := fsSandbox
	fsSandbox = t.TempDir()
	t.Cleanup(func() { fsSandbox = old })
	return filepath.Join(fsSandbox, spec.BackupRoot)
}

// sendUpload posts data in chunks of n bytes, like the browser does.
func sendUpload(t *testing.T, r *RPC, q uploadReq, data []byte, n int) (map[string]any, error) {
	var out any
	var err error
	q.Size = int64(len(data))
	for off := 0; off < len(data) || off == 0; off += n {
		end := min(off+n, len(data))
		q.Offset, q.Done, q.Data = int64(off), end == len(data), base64.StdEncoding.EncodeToString(data[off:end])
		raw, _ := json.Marshal(q)
		out, err = r.backupUpload(context.Background(), protocol.Request{Params: raw})
		if err != nil || q.Done {
			break
		}
	}
	m, _ := out.(map[string]any)
	return m, err
}

func fullTar() []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	m := []byte(`{"format":1}`)
	tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(m)), Typeflag: tar.TypeReg})
	tw.Write(m)
	tw.Close()
	return b.Bytes()
}

func tarGz(names ...string) []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, n := range names {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: 1, Typeflag: tar.TypeReg})
		tw.Write([]byte("x"))
	}
	tw.Close()
	return []byte(gzBytes(b.String()))
}

// The content says what an upload is, the name only what it is a backup of.
func TestBackupUpload(t *testing.T) {
	base := backupSandbox(t)
	r := &RPC{DryRun: true}
	zipData := zipOf(t, file("index.php", strings.Repeat("x", 5000)))
	siteTar := func(domain string) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		m, _ := json.Marshal(fullManifest{Format: fullFormat, Domain: domain, Sites: []spec.FullSite{{Domain: domain, User: "kp1"}}})
		tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(m)), Typeflag: tar.TypeReg})
		tw.Write(m)
		tw.Close()
		return b.Bytes()
	}
	const mysqlHead = "-- MySQL dump 10.13  Distrib 8.0\n--\n-- Host: localhost    Database: wp_shop\n-- ------\nCREATE TABLE t (id int);\n"
	const pgHead = "--\n-- PostgreSQL database dump\n--\nSET statement_timeout = 0;\n"
	good := []struct {
		file, kind, folder, ext string
		data                    []byte
	}{
		{"a.com_20261224-101010.zip", "site", "a.com", ".zip", zipData},
		{"a.com_20261224-101010-up (1).tar.gz", "site", "a.com", ".tar.gz", tarGz("./index.php")},
		{"a.com.zip", "site", "a.com", ".zip", zipData},
		{"Public HTML.zip", "site", "public-html", ".zip", zipData},
		{"..\\..\\etc.zip", "site", "etc", ".zip", zipData},
		{"???.zip", "site", "website", ".zip", zipData},
		{"renamed.bin", "site", "b.com", ".tar", siteTar("b.com")},
		{"mysql-shop_20261224-101010.sql.gz", "database", "mysql-shop", ".sql.gz", []byte(gzBytes(mysqlHead))},
		{"backup.sql", "database", "mysql-wp_shop", ".sql", []byte(mysqlHead)},
		{"My-Shop.sql", "database", "mysql-my_shop", ".sql", []byte("CREATE TABLE t (id int);\n")},
		{"root.sql", "database", "mysql-imported", ".sql", []byte("INSERT INTO t VALUES (1);\n")},
		{"pma.sql", "database", "mysql-blog", ".sql", []byte("-- phpMyAdmin SQL Dump\n-- version 5.2.1\n--\n-- Database: `blog`\n--\n")},
		{"app.sql", "database", "postgresql-app", ".sql", []byte(pgHead)},
		{"postgresql-app_20261224-101010.dump", "database", "postgresql-app", ".dump", []byte("PGDMP\x01\x0e\x00")},
		{"x.tar", "full", "server", ".tar", fullTar()},
		{"x.tar.gz", "full", "server", ".tar.gz", []byte(gzBytes(string(fullTar())))},
		{"plesk.tar", "plesk", "plesk", ".tar", plainTar("backup_info_2612240101.xml")},
	}
	for i, c := range good {
		res, err := sendUpload(t, r, uploadReq{Name: c.file, ID: fmt.Sprintf("%016x", i)}, c.data, 1000)
		if err != nil {
			t.Errorf("%s: %v", c.file, err)
			continue
		}
		name, _ := res["file"].(string)
		if res["kind"] != c.kind || !strings.HasPrefix(name, c.folder+"_") || !strings.HasSuffix(name, "-up"+c.ext) || !spec.ValidBackupFile(name) || !spec.UploadedBackup(name) {
			t.Errorf("%s: stored as %v %q", c.file, res["kind"], name)
		}
		if b, _ := os.ReadFile(filepath.Join(base, c.kind, c.folder, name)); !bytes.Equal(b, c.data) {
			t.Errorf("%s: content changed", c.file)
		}
		if (c.kind == "site" || c.kind == "database") && !spec.ValidBackupFolder(c.kind, c.folder) {
			t.Errorf("%s: cannot be restored from %s", c.file, c.folder)
		}
	}

	bad := []struct {
		name string
		q    uploadReq
		data []byte
	}{
		{"text", uploadReq{Name: "a.sql"}, []byte("hello, please select a file; begin\n")},
		{"web page", uploadReq{Name: "a.sql"}, []byte("<!DOCTYPE html>\n<script>\n'use strict';\n</script>")},
		{"shell script", uploadReq{Name: "a.sh"}, []byte("#!/bin/sh\nset -e\necho a; echo b\n")},
		{"binary", uploadReq{Name: "a.sql"}, []byte{1, 0, 2}},
		{"empty", uploadReq{Name: "a.sql"}, nil},
		{"zeros", uploadReq{Name: "a.tar"}, make([]byte, 4096)},
		{"plain tar of files", uploadReq{Name: "a.com.tar"}, plainTar("index.php")},
		{"bundle of a bad domain", uploadReq{Name: "a.tar"}, siteTar("../etc")},
		{"zip as Plesk", uploadReq{Kind: "plesk", Name: "a.tar"}, zipData},
		{"unknown kind", uploadReq{Kind: "site", Name: "a.com"}, zipData},
	}
	for i, c := range bad {
		c.q.ID = fmt.Sprintf("1%015x", i)
		if res, err := sendUpload(t, r, c.q, c.data, 1<<20); err == nil {
			t.Errorf("%s: accepted as %v", c.name, res)
		}
	}
	if _, err := sendUpload(t, r, uploadReq{Name: "a.zip", ID: "../../x"}, zipData, 1<<20); err == nil {
		t.Error("bad id accepted")
	}
	if ents, _ := os.ReadDir(filepath.Join(base, ".upload")); len(ents) != 0 {
		t.Errorf("rejected uploads left behind: %v", ents)
	}

	// Chunks out of order are refused.
	raw, _ := json.Marshal(uploadReq{Name: "a.zip", ID: "6123456789abcdef", Offset: 10, Data: "eA=="})
	if _, err := r.backupUpload(context.Background(), protocol.Request{Params: raw}); err == nil {
		t.Fatal("chunk without a start accepted")
	}
}

func plainTar(name string) []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: 1, Typeflag: tar.TypeReg})
	tw.Write([]byte("x"))
	tw.Close()
	return b.Bytes()
}

func TestPruneKeepsUploads(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.com_20260101-000000.tar.gz", "a.com_20260102-000000.tar.gz", "a.com_20250101-000000-up.zip", "a.com_20260103-000000.zip"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600)
	}
	e := NewExecutor(OSInfo{}, false, func(string) {})
	e.pruneBackups(dir, "a.com", 1)
	left := listBackupDir(dir, "a.com")
	if len(left) != 2 || !strings.Contains(strings.Join(left, ","), "-up.zip") || !strings.Contains(strings.Join(left, ","), "20260103") {
		t.Fatalf("left %v", left)
	}
}

func TestUniqueBackupName(t *testing.T) {
	dir := t.TempDir()
	a := uniqueBackupName(dir, "a.com", ".tar.gz")
	os.WriteFile(filepath.Join(dir, a), []byte("first"), 0o600)
	b := uniqueBackupName(dir, "a.com", ".tar.gz")
	if a == b || !spec.ValidBackupFile(b) {
		t.Fatalf("same name twice: %s %s", a, b)
	}
}

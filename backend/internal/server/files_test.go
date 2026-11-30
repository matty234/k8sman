package server

import (
	"archive/tar"
	"bytes"
	"io"
	"strings"
	"testing"
)

// The listing parser for GNU find -printf and busybox stat output, and the
// upload filter refusing names that leave the destination folder.
func TestFilesListingAndUploadNames(t *testing.T) {
	rec := func(fields ...string) string { return strings.Join(fields, "\x00") + "\x00" }

	find := rec("find", "/etc") +
		rec("d", "d", "4096", "755", "1700000000.1234567890", "root", "root", "ssl", "") +
		rec("l", "d", "7", "777", "1700000001.0", "root", "root", "alt", "/usr/x") +
		rec("f", "f", "12", "4755", "1700000002.5", "1000", "1000", "a\nb", "") +
		"f\x00f\x0099" // cut mid-record at the byte cap: dropped
	mode, dir, es, err := parseListing([]byte(find))
	if err != nil || mode != "find" || dir != "/etc" || len(es) != 3 {
		t.Fatalf("find: %v %q %q %+v", err, mode, dir, es)
	}
	if e := es[0]; e.Type != "dir" || e.Mode != "drwxr-xr-x" || e.Size != 4096 || e.MTime != 1700000000 || e.Owner != "root" {
		t.Errorf("find dir: %+v", e)
	}
	if e := es[1]; e.Type != "symlink" || e.Link != "/usr/x" || !e.LinkDir || e.Mode != "lrwxrwxrwx" {
		t.Errorf("find link: %+v", e)
	}
	if e := es[2]; e.Name != "a\nb" || e.Type != "file" || e.Mode != "-rwsr-xr-x" || e.Perm != 0o4755 {
		t.Errorf("find file: %+v", e)
	}

	stat := rec("stat", "/") +
		rec("41ed 4096 1700000000 0 0 root root", "bin", "", "") +
		rec("a1ff 7 1700000000 0 0 root root", "lib", "/usr/lib", "1") +
		rec("81a4 5 1700000000 65532 65532 UNKNOWN UNKNOWN", "app.conf", "", "") +
		rec("21b6 0 1700000000 0 0 root root", "null", "", "")
	mode, _, es, err = parseListing([]byte(stat))
	if err != nil || mode != "stat" || len(es) != 4 {
		t.Fatalf("stat: %v %q %+v", err, mode, es)
	}
	want := []struct{ typ, mode, owner string }{
		{"dir", "drwxr-xr-x", "root"}, {"symlink", "lrwxrwxrwx", "root"}, {"file", "-rw-r--r--", "65532"}, {"other", "crw-rw-rw-", "root"},
	}
	for i, w := range want {
		if es[i].Type != w.typ || es[i].Mode != w.mode || es[i].Owner != w.owner {
			t.Errorf("stat %d: %+v, want %+v", i, es[i], w)
		}
	}
	if !es[1].LinkDir || es[1].Link != "/usr/lib" {
		t.Errorf("stat link: %+v", es[1])
	}

	upload := func(names ...string) error {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, n := range names {
			_ = tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg, Size: 1, Mode: 0o644})
			_, _ = tw.Write([]byte("x"))
		}
		_ = tw.Close()
		return copyUploadTar(&b, io.Discard, &uploadStats{})
	}
	if err := upload("dir/ok.txt", "./also-ok"); err != nil {
		t.Errorf("clean names refused: %v", err)
	}
	for _, bad := range []string{"../evil", "a/../../evil", "/etc/passwd", "a/..", `..\evil`} {
		if err := upload(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

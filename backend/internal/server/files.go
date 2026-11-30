package server

// Container file browser (see API.md, "Files"). Every operation is one
// non-interactive exec of /bin/sh with a fixed script; paths and names are
// passed as positional arguments ("$1", "$2", ...), never spliced into the
// script. In debug mode the exec runs in an ephemeral debug container that
// shares the target's PID namespace, and every path is prefixed with
// /proc/<pid>/root (see filesPrelude for how <pid> is found).

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/matty234/k8sman/backend/internal/cluster"
	"github.com/matty234/k8sman/backend/internal/httpx"
)

func (s *Server) filesRoutes() {
	s.mux.HandleFunc("GET /api/files/list", s.handleFilesList)
	s.mux.HandleFunc("GET /api/files/preview", s.handleFilesPreview)
	s.mux.HandleFunc("GET /api/files/download", s.handleFilesDownload)
	s.mux.HandleFunc("POST /api/files/upload", s.handleFilesUpload)
	s.mux.HandleFunc("POST /api/files/mkdir", s.handleFilesMkdir)
	s.mux.HandleFunc("POST /api/files/rename", s.handleFilesRename)
	s.mux.HandleFunc("POST /api/files/delete", s.handleFilesDelete)
	s.mux.HandleFunc("POST /api/files/debug-container", s.handleFilesDebugContainer)
}

const (
	filesMaxEntries     = 5000
	filesListMaxBytes   = 4 << 20
	filesPreviewDefault = 512 << 10
	filesPreviewMax     = 4 << 20
)

// ---- scripts --------------------------------------------------------------------

// filesPrelude runs before every script. $1 is "" (exec in the container
// itself) or "@<containerID>" (debug mode: exec in a debug container). It
// sets R to the prefix that reaches the target's filesystem ("" or
// /proc/<pid>/root) and defines rp, which maps a target path to one that
// can be used under $R.
//
// Finding <pid>: the debug container shares the target's PID namespace
// (TargetContainerName), so it sees the target's processes next to its own.
//  1. The lowest PID whose /proc/<pid>/cgroup mentions the target's
//     container ID (from the pod status). cgroup paths carry the runtime's
//     container ID under both cgroup v1 and v2 (with a cgroup namespace,
//     a sibling container shows as "/../cri-containerd-<id>.scope").
//  2. Otherwise the lowest PID whose root directory isn't the debug
//     container's own (`-ef` on /proc/<pid>/root/ vs /proc/self/root/;
//     a root we may not stat counts as different) and isn't a pause
//     process (pods with shareProcessNamespace).
//
// Absolute symlinks inside /proc/<pid>/root would resolve against the debug
// container's root, so in debug mode rp resolves symlinks itself, component
// by component, against the target's root.
const filesPrelude = `M=$1; shift
R=
if [ -n "$M" ]; then
  id=${M#@} pid=
  if [ -n "$id" ]; then
    for d in /proc/[0-9]*; do
      p=${d#/proc/}
      [ "$p" = "$$" ] && continue
      case $(cat "$d/cgroup" 2>/dev/null) in
        *"$id"*) if [ -z "$pid" ] || [ "$p" -lt "$pid" ]; then pid=$p; fi ;;
      esac
    done
  fi
  if [ -z "$pid" ]; then
    for d in /proc/[0-9]*; do
      p=${d#/proc/}
      [ "$p" = "$$" ] && continue
      [ -d "$d" ] || continue
      [ "$d/root/" -ef /proc/self/root/ ] && continue
      [ "$(cat "$d/comm" 2>/dev/null)" = pause ] && continue
      if [ -z "$pid" ] || [ "$p" -lt "$pid" ]; then pid=$p; fi
    done
  fi
  [ -n "$pid" ] || { echo "k8sman:noTarget:" >&2; exit 3; }
  R=/proc/$pid/root
  { [ -r "$R/" ] && [ -x "$R/" ]; } || { echo "k8sman:noAccess:$pid" >&2; exit 3; }
fi
res() {
  p=$1 o= n=0
  while [ -n "$p" ]; do
    case $p in /*) p=${p#/}; continue ;; esac
    c=${p%%/*}
    case $p in */*) p=${p#*/} ;; *) p= ;; esac
    case $c in ''|.) continue ;; ..) o=${o%/*}; continue ;; esac
    if [ -L "$R$o/$c" ]; then
      n=$((n+1)); [ "$n" -gt 40 ] && { o=$o/$c; break; } # loop: let the kernel report ELOOP
      t=$(readlink "$R$o/$c")
      case $t in /*) o= ;; esac
      p=$t/$p
    else
      o=$o/$c
    fi
  done
  printf '%s' "${o:-/}"
}
rp() { if [ -n "$R" ]; then res "$1"; else printf '%s' "$1"; fi; }
fail() { echo "k8sman:$1:$2" >&2; exit 3; }
need() { command -v "$1" >/dev/null 2>&1 || fail noTool "$1"; }
`

// filesListScript: $1 dir ("" = working directory), $2 entry cap, $3 the
// listing mode if already known. Prints "<mode>\0<dir>\0", then records:
//
//	find: %y %Y %s %m %T@ %u %g %f %l, each NUL-terminated (GNU find)
//	stat: "<%f %s %Y %u %g %U %G>" name link linkIsDir (busybox/coreutils stat)
//	ls:   "<ls -lnd line>" name link linkIsDir (anything else)
//
// find is skipped in debug mode: its %Y would follow absolute symlinks in
// the debug container's root.
const filesListScript = `P=$1 cap=$2 mode=$3
[ -n "$P" ] || P=$(pwd)
D=$R$(rp "$P")
[ -e "$D" ] || fail notFound "$P"
[ -d "$D" ] || fail notDir "$P"
{ [ -r "$D" ] && [ -x "$D" ]; } || fail permissionDenied "$P"
if [ -z "$mode" ]; then
  if [ -z "$R" ] && find "$D" -maxdepth 0 -printf '' >/dev/null 2>&1; then mode=find
  elif stat -c %f / >/dev/null 2>&1; then mode=stat
  else mode=ls; fi
fi
printf '%s\0%s\0' "$mode" "$P"
if [ "$mode" = find ]; then
  exec find -H "$D" -mindepth 1 -maxdepth 1 -printf '%y\0%Y\0%s\0%m\0%T@\0%u\0%g\0%f\0%l\0'
fi
n=0
for f in "$D"/* "$D"/.[!.]* "$D"/..?*; do
  [ -e "$f" ] || [ -L "$f" ] || continue
  n=$((n+1)); [ "$n" -gt "$cap" ] && break
  b=${f##*/} t= k=
  if [ "$mode" = stat ]; then s=$(stat -c '%f %s %Y %u %g %U %G' "$f" 2>/dev/null); else s=$(ls -lnd "$f" 2>/dev/null); fi
  if [ -L "$f" ]; then
    t=$(readlink "$f" 2>/dev/null)
    if [ -n "$R" ]; then [ -d "$R$(res "$P/$b")" ] && k=1; else [ -d "$f" ] && k=1; fi
  fi
  printf '%s\0%s\0%s\0%s\0' "$s" "$b" "$t" "$k"
done
`

// $1 dir, $2 name, $3 byte limit.
const filesPreviewScript = `F=$R$(rp "$1/$2")
[ -e "$F" ] || fail notFound "$1/$2"
[ -f "$F" ] || fail notFile "$1/$2"
need head
exec head -c "$3" "$F"
`

// $1 dir, $2 name.
const filesCatScript = `F=$R$(rp "$1/$2")
[ -e "$F" ] || fail notFound "$1/$2"
[ -f "$F" ] || fail notFile "$1/$2"
exec cat "$F"
`

// $1 dir, then ./names.
const filesTarScript = `D=$R$(rp "$1"); shift
need tar
cd "$D" || fail notFound ""
exec tar -cf - "$@"
`

// $1 dir; the archive arrives on stdin.
const filesUntarScript = `D=$R$(rp "$1")
[ -d "$D" ] || fail notDir "$1"
need tar
cd "$D" || fail notFound "$1"
exec tar -xf -
`

// $1 dir, $2 name.
const filesMkdirScript = `D=$R$(rp "$1")
[ -d "$D" ] || fail notDir "$1"
if [ -e "$D/$2" ] || [ -L "$D/$2" ]; then fail exists "$2"; fi
exec mkdir "$D/$2"
`

// $1 dir, $2 name, $3 new dir, $4 new name.
const filesRenameScript = `A=$R$(rp "$1")/$2
B=$R$(rp "$3")/$4
[ -e "$A" ] || [ -L "$A" ] || fail notFound "$1/$2"
if [ -e "$B" ] || [ -L "$B" ]; then fail exists "$3/$4"; fi
exec mv "$A" "$B"
`

// $1 dir, then ./names.
const filesDeleteScript = `D=$R$(rp "$1"); shift
cd "$D" || fail notFound ""
exec rm -rf "$@"
`

// ---- target ---------------------------------------------------------------------

// fileTarget is where a request's exec runs.
type fileTarget struct {
	c         *cluster.Clients
	pod       *corev1.Pod
	ns, name  string
	container string // the container being browsed
	// debugger, when set, is the ephemeral container the exec runs in;
	// containerID is the target's runtime ID (for finding its PID).
	debugger    string
	containerID string
}

func (t *fileTarget) execContainer() string {
	if t.debugger != "" {
		return t.debugger
	}
	return t.container
}

// modeKey identifies the container (and image instance) a listing mode was
// detected for.
func (t *fileTarget) modeKey() string {
	return strings.Join([]string{t.c.Context, t.ns, t.name, string(t.pod.UID), t.container, t.debugger}, "\x00")
}

// filesModes remembers the listing mode (find, stat, ls) per container.
var filesModes sync.Map

// filesErr is an error answer: HTTP status, reason and message, plus a
// running debug container the UI may browse through instead (noShell).
type filesErr struct {
	status   int
	reason   string
	msg      string
	debugger string
}

func (e *filesErr) Error() string { return e.msg }

func ferr(status int, reason, format string, a ...any) *filesErr {
	return &filesErr{status: status, reason: reason, msg: fmt.Sprintf(format, a...)}
}

func writeFilesErr(w http.ResponseWriter, err error) {
	var fe *filesErr
	if !errors.As(err, &fe) {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, fe.status, struct {
		httpx.ErrorBody
		DebugContainer string `json:"debugContainer,omitempty"`
	}{httpx.ErrorBody{Error: fe.msg, Code: fe.status, Reason: fe.reason}, fe.debugger})
}

// fileTargetFor resolves ?namespace=&pod=&container=&debug=&context=.
// Exec is refused on read-only contexts, so the whole browser is.
func (s *Server) fileTargetFor(ctx context.Context, r *http.Request) (*fileTarget, error) {
	if s.isReadOnly() {
		return nil, ferr(http.StatusForbidden, "Forbidden", "the file browser runs commands in the container (exec), which is disabled: %s", s.readOnlyMessage())
	}
	q := r.URL.Query()
	ns, name := q.Get("namespace"), q.Get("pod")
	if ns == "" || name == "" {
		return nil, ferr(http.StatusBadRequest, "BadRequest", "namespace and pod are required")
	}
	c := s.mgr.Clients()
	if want := q.Get("context"); want != "" && want != c.Context {
		return nil, ferr(http.StatusConflict, "ContextChanged", "this tab belongs to context %q; the app is now on %q", want, c.Context)
	}
	pod, err := c.Typed.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return nil, ferr(http.StatusNotFound, reasonPodNotFound, "pod %s/%s not found", ns, name)
		case apierrors.IsForbidden(err):
			return nil, ferr(http.StatusForbidden, reasonForbidden, "%v", err)
		}
		return nil, err
	}
	container, reason, err := resolveContainer(pod, q.Get("container"))
	if err != nil {
		return nil, ferr(statusForReason(reason), reason, "%v", err)
	}
	t := &fileTarget{c: c, pod: pod, ns: ns, name: name, container: container}
	if dbg := q.Get("debug"); dbg != "" {
		isEph := false
		for _, ec := range pod.Spec.EphemeralContainers {
			isEph = isEph || ec.Name == dbg
		}
		if !isEph {
			return nil, ferr(http.StatusBadRequest, reasonContainerNotFound, "%q is not an ephemeral container of pod %s", dbg, name)
		}
		if _, reason, err := resolveContainer(pod, dbg); err != nil {
			return nil, ferr(statusForReason(reason), reason, "debug container: %v", err)
		}
		t.debugger = dbg
		for _, st := range pod.Status.ContainerStatuses {
			if st.Name == container {
				if _, id, ok := strings.Cut(st.ContainerID, "://"); ok {
					t.containerID = id
				}
			}
		}
	}
	return t, nil
}

func statusForReason(reason string) int {
	switch reason {
	case reasonPodNotFound, reasonContainerNotFound, "notFound":
		return http.StatusNotFound
	case reasonContainerNotRunning, "exists", "targetNotFound", "ContextChanged":
		return http.StatusConflict
	case reasonForbidden, "permissionDenied", "Forbidden":
		return http.StatusForbidden
	case reasonNoShell, "noTool", "readOnlyFilesystem":
		return http.StatusUnprocessableEntity
	case "notDirectory", "notFile", "BadRequest":
		return http.StatusBadRequest
	case "noSpace":
		return http.StatusInsufficientStorage
	}
	return http.StatusBadGateway
}

// run executes script (after filesPrelude) with args, streaming stdin and
// stdout. It returns what the script wrote to stderr (capped).
func (t *fileTarget) run(ctx context.Context, script string, args []string, stdin io.Reader, stdout io.Writer) (string, error) {
	mark := ""
	if t.debugger != "" {
		mark = "@" + t.containerID
	}
	cmd := append([]string{"/bin/sh", "-c", filesPrelude + script, "k8sman", mark}, args...)
	ex, err := newExecutor(t.c, t.ns, t.name, &corev1.PodExecOptions{
		Container: t.execContainer(),
		Command:   cmd,
		Stdin:     stdin != nil,
		Stdout:    true,
		Stderr:    true,
	})
	if err != nil {
		return "", err
	}
	stderr := &capBuffer{max: 64 << 10}
	err = ex.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: stdin, Stdout: stdout, Stderr: stderr})
	return stderr.String(), err
}

// capBuffer keeps the first max bytes written to it and reports whether
// more were offered. With stop set, overflowing returns an error (which
// ends the exec stream).
type capBuffer struct {
	bytes.Buffer
	max  int
	over bool
	stop bool
}

var errCapReached = errors.New("output limit reached")

func (b *capBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); len(p) > room {
		b.over = true
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		if b.stop {
			return 0, errCapReached
		}
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

var procRootRE = regexp.MustCompile(`/proc/[0-9]+/root`)

// classifyFiles turns a failed run into a filesErr: the scripts' own
// "k8sman:<reason>:<detail>" lines first, then exec failures (no shell,
// RBAC) and the usual errno texts from the tools.
func (t *fileTarget) classify(err error, stderr string, sawOutput bool) *filesErr {
	stderr = strings.TrimSpace(procRootRE.ReplaceAllString(stderr, ""))
	for line := range strings.SplitSeq(stderr, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "k8sman:")
		if !ok {
			continue
		}
		reason, detail, _ := strings.Cut(rest, ":")
		switch reason {
		case "noTool":
			msg := fmt.Sprintf("The container has no %s command.", detail)
			if detail == "tar" {
				msg += " Folders and multiple files can't be downloaded or uploaded; single files can still be downloaded."
			}
			return &filesErr{http.StatusUnprocessableEntity, "noTool", msg, ""}
		case "notFound":
			return ferr(http.StatusNotFound, "notFound", "%s: no such file or directory", detail)
		case "notDir":
			return ferr(http.StatusBadRequest, "notDirectory", "%s is not a directory", detail)
		case "notFile":
			return ferr(http.StatusBadRequest, "notFile", "%s is not a regular file", detail)
		case "exists":
			return ferr(http.StatusConflict, "exists", "%s already exists", detail)
		case "permissionDenied":
			return ferr(http.StatusForbidden, "permissionDenied", "%s: permission denied", detail)
		case "noTarget":
			return ferr(http.StatusConflict, "targetNotFound", "could not find the processes of container %q from debug container %q", t.container, t.debugger)
		case "noAccess":
			return ferr(http.StatusForbidden, "permissionDenied",
				"debug container %q can't open the filesystem of %q (/proc/%s/root): the target probably runs as another user and the debug container lacks CAP_SYS_PTRACE (often refused by Pod Security admission)",
				t.debugger, t.container, detail)
		}
	}
	code, reason := classifyExecError(err, true, sawOutput)
	switch reason {
	case reasonNoShell:
		// The scripts' own commands missing also exit 127: "sh: tar: not found".
		if tool := missingTool(stderr); tool != "" && tool != "sh" && tool != "/bin/sh" {
			return ferr(http.StatusUnprocessableEntity, "noTool", "The container has no %s command.", tool)
		}
		fe := ferr(http.StatusUnprocessableEntity, reasonNoShell, "Container %q has no /bin/sh (the image may be distroless), so its files can't be browsed directly.", t.container)
		if t.debugger == "" {
			fe.debugger = reusableDebugger(t.pod, t.container)
		}
		return fe
	case reasonForbidden:
		return ferr(http.StatusForbidden, reasonForbidden, "%v", err)
	case reasonContainerNotFound:
		return ferr(http.StatusNotFound, reasonContainerNotFound, "%v", err)
	}
	low := strings.ToLower(stderr)
	msg := firstLines(stderr, 3)
	if msg == "" && err != nil {
		msg = err.Error()
	}
	for _, m := range []struct{ text, reason string }{
		{"permission denied", "permissionDenied"},
		{"operation not permitted", "permissionDenied"},
		{"read-only file system", "readOnlyFilesystem"},
		{"no such file or directory", "notFound"},
		{"can't cd", "notFound"},
		{"not a directory", "notDirectory"},
		{"file exists", "exists"},
		{"no space left", "noSpace"},
	} {
		if strings.Contains(low, m.text) {
			return ferr(statusForReason(m.reason), m.reason, "%s", msg)
		}
	}
	if code > 0 && msg == "" {
		msg = fmt.Sprintf("command exited with code %d", code)
	}
	return ferr(http.StatusBadGateway, reasonExecFailed, "%s", msg)
}

var missingToolRE = regexp.MustCompile(`(?m)(?:^|: )([A-Za-z0-9_./-]+): (?:command )?not found`)

func missingTool(stderr string) string {
	if m := missingToolRE.FindStringSubmatch(stderr); m != nil {
		return m[1]
	}
	return ""
}

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	out := strings.TrimSpace(strings.Join(lines, "\n"))
	if len(out) > 600 {
		out = out[:600] + "…"
	}
	return out
}

// reusableDebugger is a running debugger* ephemeral container targeting
// container, preferring one with CAP_SYS_PTRACE ("" = none).
func reusableDebugger(pod *corev1.Pod, container string) string {
	running := map[string]bool{}
	for _, st := range pod.Status.EphemeralContainerStatuses {
		running[st.Name] = st.State.Running != nil
	}
	best := ""
	for _, ec := range pod.Spec.EphemeralContainers {
		if ec.TargetContainerName != container || !strings.HasPrefix(ec.Name, "debugger") || !running[ec.Name] {
			continue
		}
		if hasPtrace(ec.SecurityContext) {
			return ec.Name
		}
		if best == "" {
			best = ec.Name
		}
	}
	return best
}

func hasPtrace(sc *corev1.SecurityContext) bool {
	if sc == nil || sc.Capabilities == nil {
		return false
	}
	for _, c := range sc.Capabilities.Add {
		if c == "SYS_PTRACE" || c == "CAP_SYS_PTRACE" {
			return true
		}
	}
	return false
}

// ---- paths ----------------------------------------------------------------------

// cleanDir checks an absolute directory path and cleans it.
func cleanDir(p string) (string, error) {
	if p == "" || p[0] != '/' || strings.ContainsRune(p, 0) {
		return "", ferr(http.StatusBadRequest, "BadRequest", "path %q must be absolute", p)
	}
	return path.Clean(p), nil
}

// checkName accepts one path component: not empty, ".", ".." or containing "/".
func checkName(n string) error {
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, "/\x00") {
		return ferr(http.StatusBadRequest, "BadRequest", "invalid name %q", n)
	}
	return nil
}

// ---- list -----------------------------------------------------------------------

// FileEntry is one directory entry.
type FileEntry struct {
	Name string `json:"name"`
	// Type is file, dir, symlink or other (devices, FIFOs, sockets).
	Type string `json:"type"`
	Size int64  `json:"size"`
	// Mode is ls-style, e.g. "drwxr-xr-x"; Perm the permission bits.
	Mode  string `json:"mode"`
	Perm  uint32 `json:"perm"`
	MTime int64  `json:"mtime,omitempty"`
	Owner string `json:"owner,omitempty"`
	Group string `json:"group,omitempty"`
	// Link is a symlink's target; LinkDir whether it leads to a directory.
	Link    string `json:"link,omitempty"`
	LinkDir bool   `json:"linkDir,omitempty"`
}

// parseListing decodes filesListScript's output. A trailing partial record
// (output cut at the byte cap) is dropped.
func parseListing(out []byte) (mode, dir string, entries []FileEntry, err error) {
	f := strings.Split(string(out), "\x00")
	if len(f) < 3 {
		return "", "", nil, errors.New("no listing header")
	}
	mode, dir, f = f[0], f[1], f[2:]
	f = f[:len(f)-1] // after the final NUL
	switch mode {
	case "find":
		for ; len(f) >= 9; f = f[9:] {
			entries = append(entries, findEntry(f[:9]))
		}
	case "stat", "ls":
		for ; len(f) >= 4; f = f[4:] {
			e := FileEntry{Name: f[1], Link: f[2], LinkDir: f[3] == "1"}
			if mode == "stat" {
				statEntry(&e, f[0])
			} else {
				lsEntry(&e, f[0])
			}
			entries = append(entries, e)
		}
	default:
		return "", "", nil, fmt.Errorf("unknown listing mode %q", mode)
	}
	return mode, dir, entries, nil
}

// findEntry: %y %Y %s %m %T@ %u %g %f %l.
func findEntry(f []string) FileEntry {
	e := FileEntry{Name: f[7], Owner: f[5], Group: f[6], Link: f[8]}
	e.Size, _ = strconv.ParseInt(f[2], 10, 64)
	perm, _ := strconv.ParseUint(f[3], 8, 32)
	e.Perm = uint32(perm)
	if sec, _, _ := strings.Cut(f[4], "."); sec != "" {
		e.MTime, _ = strconv.ParseInt(sec, 10, 64)
	}
	typ := byte('f')
	if f[0] != "" {
		typ = f[0][0]
	}
	e.Type, e.Mode = typeAndMode(typ, e.Perm)
	if e.Type == "symlink" {
		e.LinkDir = f[1] == "d"
	} else {
		e.Link = ""
	}
	return e
}

// statEntry: "%f %s %Y %u %g %U %G" (%f is the raw mode in hex).
func statEntry(e *FileEntry, s string) {
	fs := strings.Fields(s)
	if len(fs) < 5 {
		e.Type, e.Mode = typeAndMode('?', 0)
		return
	}
	raw, _ := strconv.ParseUint(fs[0], 16, 32)
	e.Size, _ = strconv.ParseInt(fs[1], 10, 64)
	e.MTime, _ = strconv.ParseInt(fs[2], 10, 64)
	e.Owner, e.Group = fs[3], fs[4]
	if len(fs) >= 7 {
		if fs[5] != "UNKNOWN" {
			e.Owner = fs[5]
		}
		if fs[6] != "UNKNOWN" {
			e.Group = fs[6]
		}
	}
	typ := byte('?')
	switch raw & 0o170000 {
	case 0o100000:
		typ = 'f'
	case 0o040000:
		typ = 'd'
	case 0o120000:
		typ = 'l'
	case 0o020000:
		typ = 'c'
	case 0o060000:
		typ = 'b'
	case 0o010000:
		typ = 'p'
	case 0o140000:
		typ = 's'
	}
	e.Perm = uint32(raw & 0o7777)
	e.Type, e.Mode = typeAndMode(typ, e.Perm)
}

// lsEntry: an `ls -lnd` line ("drwxr-xr-x 2 0 0 4096 Jan 1 00:00 /x").
// The modification time isn't parsed (its format varies).
func lsEntry(e *FileEntry, s string) {
	fs := strings.Fields(s)
	if len(fs) < 5 || len(fs[0]) < 10 {
		e.Type, e.Mode = typeAndMode('?', 0)
		return
	}
	m := fs[0][:10]
	var perm uint32
	for i, bit := range []uint32{0o400, 0o200, 0o100, 0o40, 0o20, 0o10, 0o4, 0o2, 0o1} {
		c := m[i+1]
		if c != '-' && c != 'S' && c != 'T' {
			perm |= bit
		}
		switch {
		case i == 2 && (c == 's' || c == 'S'):
			perm |= 0o4000
		case i == 5 && (c == 's' || c == 'S'):
			perm |= 0o2000
		case i == 8 && (c == 't' || c == 'T'):
			perm |= 0o1000
		}
	}
	e.Perm = perm
	e.Owner, e.Group = fs[2], fs[3]
	e.Size, _ = strconv.ParseInt(fs[4], 10, 64) // "5," for devices: 0
	typ := m[0]
	if typ == '-' {
		typ = 'f'
	}
	e.Type, e.Mode = typeAndMode(typ, perm)
	if e.Type == "symlink" && e.Link == "" {
		if _, target, ok := strings.Cut(s, " -> "); ok {
			e.Link = target
		}
	}
}

// typeAndMode maps a find-style type letter and permission bits to the
// entry type and an ls-style mode string.
func typeAndMode(typ byte, perm uint32) (string, string) {
	t, letter := "other", byte('?')
	switch typ {
	case 'f':
		t, letter = "file", '-'
	case 'd':
		t, letter = "dir", 'd'
	case 'l':
		t, letter = "symlink", 'l'
	case 'c', 'b', 'p', 's':
		letter = typ
	}
	return t, lsMode(letter, perm)
}

// lsMode is ls's mode column, e.g. "drwxr-sr-x".
func lsMode(letter byte, perm uint32) string {
	b := []byte{letter, '-', '-', '-', '-', '-', '-', '-', '-', '-'}
	for i, c := range "rwxrwxrwx" {
		if perm&(1<<uint(8-i)) != 0 {
			b[i+1] = byte(c)
		}
	}
	special := func(i int, bit uint32, set, unset byte) {
		if perm&bit != 0 {
			if b[i] == 'x' {
				b[i] = set
			} else {
				b[i] = unset
			}
		}
	}
	special(3, 0o4000, 's', 'S')
	special(6, 0o2000, 's', 'S')
	special(9, 0o1000, 't', 'T')
	return string(b)
}

func (s *Server) handleFilesList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	t, err := s.fileTargetFor(ctx, r)
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	dir := r.URL.Query().Get("path")
	if dir != "" {
		if dir, err = cleanDir(dir); err != nil {
			writeFilesErr(w, err)
			return
		}
	} else if t.debugger != "" {
		dir = "/" // the debug container's working directory says nothing about the target's
	}
	key := t.modeKey()
	mode, _ := filesModes.Load(key)
	modeHint, _ := mode.(string)
	out := &capBuffer{max: filesListMaxBytes, stop: true}
	stderr, err := t.run(ctx, filesListScript, []string{dir, strconv.Itoa(filesMaxEntries), modeHint}, nil, out)
	got, resolved, entries, perr := parseListing(out.Bytes())
	if perr != nil {
		filesModes.Delete(key)
		if err == nil {
			err = perr
		}
		writeFilesErr(w, t.classify(err, stderr, out.Len() > 0))
		return
	}
	filesModes.Store(key, got)
	truncated := out.over || len(entries) > filesMaxEntries
	if len(entries) > filesMaxEntries {
		entries = entries[:filesMaxEntries]
	}
	if entries == nil {
		entries = []FileEntry{}
	}
	resp := map[string]any{
		"context":   t.c.Context,
		"container": t.container,
		"path":      resolved,
		"mode":      got,
		"entries":   entries,
		"truncated": truncated,
	}
	if t.debugger != "" {
		resp["debugContainer"] = t.debugger
	}
	if err != nil && !out.over {
		// The listing came, but something went wrong part-way (find
		// couldn't stat an entry, the directory changed meanwhile).
		resp["warning"] = t.classify(err, stderr, true).msg
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// ---- preview --------------------------------------------------------------------

func (s *Server) handleFilesPreview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	t, err := s.fileTargetFor(ctx, r)
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	q := r.URL.Query()
	dir, err := cleanDir(q.Get("dir"))
	if err == nil {
		err = checkName(q.Get("name"))
	}
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	limit := filesPreviewDefault
	if n, e := strconv.Atoi(q.Get("limit")); e == nil && n > 0 {
		limit = min(n, filesPreviewMax)
	}
	out := &capBuffer{max: limit + 1}
	stderr, err := t.run(ctx, filesPreviewScript, []string{dir, q.Get("name"), strconv.Itoa(limit + 1)}, nil, out)
	if err != nil {
		writeFilesErr(w, t.classify(err, stderr, out.Len() > 0))
		return
	}
	b := out.Bytes()
	truncated := len(b) > limit
	if truncated {
		b = b[:limit]
	}
	binary := looksBinary(b, truncated)
	resp := map[string]any{"context": t.c.Context, "dir": dir, "name": q.Get("name"), "bytes": len(b), "truncated": truncated, "binary": binary}
	if !binary {
		resp["text"] = string(b)
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// looksBinary: a NUL byte in the first 8 KiB, or not UTF-8 (allowing a
// rune cut at the end of a truncated preview).
func looksBinary(b []byte, truncated bool) bool {
	if bytes.IndexByte(b[:min(len(b), 8<<10)], 0) >= 0 {
		return true
	}
	if truncated {
		for i := 0; i < 3 && len(b) > 0 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	return !utf8.Valid(b)
}

// ---- download -------------------------------------------------------------------

// lazyHeaders sets the download headers on the first write, so a failure
// before any output can still answer with a JSON error.
type lazyHeaders struct {
	w       http.ResponseWriter
	set     func()
	started bool
	n       int64
}

func (l *lazyHeaders) Write(p []byte) (int, error) {
	if !l.started {
		l.started = true
		l.set()
	}
	n, err := l.w.Write(p)
	l.n += int64(n)
	return n, err
}

func (s *Server) handleFilesDownload(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	t, err := s.fileTargetFor(ctx, r)
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	q := r.URL.Query()
	dir, err := cleanDir(q.Get("dir"))
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	names := q["name"]
	if len(names) == 0 {
		writeFilesErr(w, ferr(http.StatusBadRequest, "BadRequest", "name is required"))
		return
	}
	for _, n := range names {
		if err := checkName(n); err != nil {
			writeFilesErr(w, err)
			return
		}
	}
	raw := q.Get("format") == "raw"
	if raw && len(names) != 1 {
		writeFilesErr(w, ferr(http.StatusBadRequest, "BadRequest", "format=raw takes one name"))
		return
	}
	filename, script, args := names[0], filesCatScript, []string{dir, names[0]}
	if !raw {
		script, args = filesTarScript, []string{dir}
		for _, n := range names {
			args = append(args, "./"+n) // never read as an option
		}
		filename = names[0] + ".tar"
		if len(names) > 1 {
			filename = path.Base(dir) + ".tar"
			if dir == "/" {
				filename = t.name + ".tar"
			}
		}
	}
	out := &lazyHeaders{w: w, set: func() {
		h := w.Header()
		if raw {
			h.Set("Content-Type", "application/octet-stream")
		} else {
			h.Set("Content-Type", "application/x-tar")
		}
		h.Set("Content-Disposition", contentDisposition(filename))
		h.Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
	}}
	stderr, err := t.run(ctx, script, args, nil, out)
	if !out.started {
		if err != nil {
			writeFilesErr(w, t.classify(err, stderr, false))
			return
		}
		out.set() // an empty file
		return
	}
	if err != nil && ctx.Err() == nil {
		// Too late for a status: cut the response so the client sees it
		// was incomplete rather than a short file.
		log.Printf("files: download %s/%s %s: %v (%s)", t.ns, t.name, dir, err, firstLines(stderr, 2))
		panic(http.ErrAbortHandler)
	}
}

// contentDisposition is an attachment header for name (RFC 6266/5987).
func contentDisposition(name string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, urlPathEscape(name))
}

func urlPathEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// ---- upload ---------------------------------------------------------------------

// uploadStats counts what an upload wrote.
type uploadStats struct {
	files int
	bytes int64
}

// copyUploadTar re-writes the client's tar into w, refusing anything that
// could land outside the destination: absolute names, ".." components, and
// every entry type but regular files and directories (no links, devices).
// Ownership becomes 0:0 and only permission bits are kept.
func copyUploadTar(r io.Reader, w io.Writer, st *uploadStats) error {
	tr := tar.NewReader(r)
	tw := tar.NewWriter(w)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ferr(http.StatusBadRequest, "BadRequest", "reading the upload: %v", err)
		}
		name, err := uploadName(h.Name)
		if err != nil {
			return err
		}
		out := &tar.Header{Name: name, Mode: h.Mode & 0o777, ModTime: h.ModTime, Format: tar.FormatPAX}
		switch h.Typeflag {
		case tar.TypeDir:
			out.Typeflag = tar.TypeDir
			out.Name += "/"
		case tar.TypeReg, tar.TypeRegA: //nolint:staticcheck // old archives
			out.Typeflag, out.Size = tar.TypeReg, h.Size
		default:
			return ferr(http.StatusBadRequest, "BadRequest", "%s: only files and folders can be uploaded", h.Name)
		}
		if err := tw.WriteHeader(out); err != nil {
			return err
		}
		if out.Typeflag == tar.TypeReg {
			n, err := io.Copy(tw, tr)
			st.bytes += n
			if err != nil {
				return err
			}
			st.files++
		}
	}
	return tw.Close()
}

// uploadName cleans an archive member name, refusing ones that escape the
// destination.
func uploadName(n string) (string, error) {
	n = strings.TrimSuffix(strings.ReplaceAll(n, "\\", "/"), "/")
	bad := n == "" || strings.HasPrefix(n, "/") || strings.ContainsRune(n, 0)
	for c := range strings.SplitSeq(n, "/") {
		bad = bad || c == ".."
	}
	clean := path.Clean(n)
	if bad || clean == "." || strings.HasPrefix(clean, "../") {
		return "", ferr(http.StatusBadRequest, "BadRequest", "refusing upload entry %q: names must stay inside the destination folder", n)
	}
	return clean, nil
}

func (s *Server) handleFilesUpload(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	t, err := s.fileTargetFor(ctx, r)
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	dir, err := cleanDir(r.URL.Query().Get("path"))
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	pr, pw := io.Pipe()
	var st uploadStats
	var copyErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		copyErr = copyUploadTar(r.Body, pw, &st)
		if copyErr != nil {
			cancel() // don't let tar finish a refused archive
		}
		_ = pw.CloseWithError(copyErr)
	}()
	stderr, err := t.run(ctx, filesUntarScript, []string{dir}, pr, io.Discard)
	_ = pr.CloseWithError(errors.New("exec ended"))
	<-done
	if copyErr != nil && !errors.Is(copyErr, io.ErrClosedPipe) && r.Context().Err() == nil {
		var fe *filesErr
		if !errors.As(copyErr, &fe) {
			if err != nil {
				writeFilesErr(w, t.classify(err, stderr, false))
				return
			}
			fe = ferr(http.StatusBadRequest, "BadRequest", "upload: %v", copyErr)
		}
		writeFilesErr(w, fe)
		return
	}
	if err != nil {
		writeFilesErr(w, t.classify(err, stderr, false))
		return
	}
	log.Printf("files: uploaded %d files (%d bytes) to %s/%s:%s%s", st.files, st.bytes, t.ns, t.name, t.container, dir)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"context": t.c.Context, "path": dir, "files": st.files, "bytes": st.bytes})
}

// ---- mkdir, rename, delete --------------------------------------------------------

func (s *Server) filesMutation(w http.ResponseWriter, r *http.Request, build func(t *fileTarget) (script string, args []string, err error)) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	t, err := s.fileTargetFor(ctx, r)
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	script, args, err := build(t)
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	stderr, err := t.run(ctx, script, args, nil, io.Discard)
	if err != nil {
		writeFilesErr(w, t.classify(err, stderr, false))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"context": t.c.Context, "ok": true})
}

func (s *Server) handleFilesMkdir(w http.ResponseWriter, r *http.Request) {
	body, ok := httpx.DecodeJSON[struct {
		Dir  string `json:"dir"`
		Name string `json:"name"`
	}](w, r, 1<<16)
	if !ok {
		return
	}
	s.filesMutation(w, r, func(*fileTarget) (string, []string, error) {
		dir, err := cleanDir(body.Dir)
		if err == nil {
			err = checkName(body.Name)
		}
		return filesMkdirScript, []string{dir, body.Name}, err
	})
}

func (s *Server) handleFilesRename(w http.ResponseWriter, r *http.Request) {
	body, ok := httpx.DecodeJSON[struct {
		Dir     string `json:"dir"`
		Name    string `json:"name"`
		NewDir  string `json:"newDir"`
		NewName string `json:"newName"`
	}](w, r, 1<<16)
	if !ok {
		return
	}
	s.filesMutation(w, r, func(*fileTarget) (string, []string, error) {
		if body.NewDir == "" {
			body.NewDir = body.Dir
		}
		dir, err := cleanDir(body.Dir)
		if err != nil {
			return "", nil, err
		}
		newDir, err := cleanDir(body.NewDir)
		if err != nil {
			return "", nil, err
		}
		if err := checkName(body.Name); err != nil {
			return "", nil, err
		}
		if err := checkName(body.NewName); err != nil {
			return "", nil, err
		}
		return filesRenameScript, []string{dir, body.Name, newDir, body.NewName}, nil
	})
}

func (s *Server) handleFilesDelete(w http.ResponseWriter, r *http.Request) {
	body, ok := httpx.DecodeJSON[struct {
		Dir   string   `json:"dir"`
		Names []string `json:"names"`
	}](w, r, 1<<20)
	if !ok {
		return
	}
	s.filesMutation(w, r, func(*fileTarget) (string, []string, error) {
		dir, err := cleanDir(body.Dir)
		if err != nil {
			return "", nil, err
		}
		if len(body.Names) == 0 {
			return "", nil, ferr(http.StatusBadRequest, "BadRequest", "names is required")
		}
		args := []string{dir}
		for _, n := range body.Names {
			if err := checkName(n); err != nil {
				return "", nil, err
			}
			args = append(args, "./"+n)
		}
		return filesDeleteScript, args, nil
	})
}

// ---- debug container ------------------------------------------------------------

// handleFilesDebugContainer finds or adds the ephemeral container the
// browser uses for a container without a shell: a running debugger*
// targeting it is reused; otherwise one is added (image default busybox)
// with CAP_SYS_PTRACE, so it can open /proc/<pid>/root of a target running
// as another user, retrying without it when Pod Security admission refuses.
func (s *Server) handleFilesDebugContainer(w http.ResponseWriter, r *http.Request) {
	body, ok := httpx.DecodeJSON[struct {
		Image string `json:"image"`
	}](w, r, 1<<16)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	t, err := s.fileTargetFor(ctx, r)
	if err != nil {
		writeFilesErr(w, err)
		return
	}
	if name := reusableDebugger(t.pod, t.container); name != "" {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"name": name, "reused": true, "context": t.c.Context})
		return
	}
	image := body.Image
	if image == "" {
		image = defaultDebugImage
	}
	if strings.ContainsAny(image, " \t\n") {
		writeFilesErr(w, ferr(http.StatusBadRequest, "BadRequest", "image %q is invalid", image))
		return
	}
	req := DebugContainerRequest{Namespace: t.ns, Pod: t.name, TargetContainer: t.container, Image: image, ptrace: true}
	name, note, err := s.addDebugContainer(ctx, t.c, req)
	if err != nil && apierrors.IsForbidden(err) && strings.Contains(err.Error(), "PodSecurity") {
		req.ptrace = false
		name, note, err = s.addDebugContainer(ctx, t.c, req)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := waitEphemeralRunning(ctx, t.c, t.ns, t.name, name); err != nil {
		httpx.WriteError(w, http.StatusGatewayTimeout, "DebugContainerNotRunning", err.Error())
		return
	}
	log.Printf("files: debug container %s added to %s/%s (image %s, target %q, ptrace %v)", name, t.ns, t.name, image, t.container, req.ptrace)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"name": name, "image": image, "reused": false, "ptrace": req.ptrace && note == "", "note": note, "context": t.c.Context})
}

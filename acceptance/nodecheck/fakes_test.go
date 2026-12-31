package nodecheck_test

// The fakes the payload reaches through PATH: ssh, rsync and podman on the host, and podman on the node. Each is this
// test binary re-entered by a wrapper script with its role and the fixture root R. The node's filesystem is R/node
// laid over the host's: the node holds a host path P at R/node+P, the same absolute path as the host's, which the
// fake ssh makes true by rewriting R to R/node+R in the remote command and its stdin (and back in its output), and
// the fake rsync by copying to R/node+P. So a node command really runs in a shell, with what the payload quoted,
// and a removal on the node never touches the host's own workspace.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	fakeRoleEnv = "FARO_NODECHECK_FAKE"
	fakeRootEnv = "FARO_NODECHECK_ROOT"
	// fakeBound ends a fake's own wait (a hanging check, an attached start) when nothing ever ends it, so a broken
	// payload leaves no process behind the suite.
	fakeBound = 3 * time.Minute
	// fakeImageHeader starts the archive the host's fake podman save writes and the node's load reads.
	fakeImageHeader = "FAKE-IMAGE id="
)

func runFake(role, root string, args []string) int {
	if root == "" {
		_, _ = fmt.Fprintln(os.Stderr, "fake: no fixture root")
		return 70
	}
	switch role {
	case "ssh":
		return fakeSSH(root, args)
	case "rsync":
		return fakeRsync(root, args)
	case "host-podman":
		return fakePodman{root: root, side: "host"}.run(args)
	case "node-podman":
		return fakePodman{root: root, side: "node"}.run(args)
	}
	_, _ = fmt.Fprintln(os.Stderr, "fake: unknown role "+role)
	return 70
}

// nodeRoot is where the node's filesystem starts: R/node.
func nodeRoot(root string) string { return filepath.Join(root, "node") }

// appendLine appends one line to path, creating it; a fake's logs and the shared event order use it.
func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Close()
}

func appendJSON(path string, v any) {
	raw, err := json.Marshal(v)
	if err == nil {
		appendLine(path, string(raw))
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// sshCall is one ssh invocation as the fake recorded it: the destination and the remote command as ssh joined it.
type sshCall struct {
	Dest    string `json:"dest"`
	Command string `json:"command"`
}

// fakeSSH runs the remote command the way ssh does: its words joined by spaces into one string a shell on the node
// parses. R/node-down makes every call fail as an unreachable node does, exit 255.
func fakeSSH(root string, args []string) int {
	dest, command, err := parseSSH(args)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "fake ssh: "+err.Error())
		return 255
	}
	appendJSON(filepath.Join(root, "ssh.jsonl"), sshCall{Dest: dest, Command: command})
	appendLine(filepath.Join(root, "events"), "ssh")
	if exists(filepath.Join(root, "node-down")) {
		_, _ = fmt.Fprintf(os.Stderr, "ssh: connect to host %s port 22: No route to host\n", dest)
		return 255
	}
	alias, _ := os.ReadFile(filepath.Join(root, "node-alias"))
	if dest != strings.TrimSpace(string(alias)) {
		_, _ = fmt.Fprintf(os.Stderr, "ssh: Could not resolve hostname %s: Name or service not known\n", dest)
		return 255
	}
	host, node := root, nodeRoot(root)+root
	stdin, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 255
	}
	cmd := exec.Command("/bin/sh", "-c", strings.ReplaceAll(command, host, node))
	cmd.Stdin = bytes.NewReader(bytes.ReplaceAll(stdin, []byte(host), []byte(node)))
	out, errOut := &unrooting{w: os.Stdout, from: node, to: host}, &unrooting{w: os.Stderr, from: node, to: host}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.Env = []string{"PATH=" + filepath.Join(root, "node-bin") + ":/usr/bin:/bin", "HOME=" + node + "/home", "LANG=C"}
	err = cmd.Run()
	out.flush()
	errOut.flush()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exitErr) && exitErr.ExitCode() >= 0:
		return exitErr.ExitCode()
	default:
		// A remote command ended by a signal, or one the node could not start: ssh's own failure.
		return 255
	}
}

// parseSSH reads ssh's options up to the destination; every word after it is the remote command.
func parseSSH(args []string) (string, string, error) {
	const withValue = "BbcDEeFIiJLlmOoPpQRSWw"
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		i++
		for j := 1; j < len(a); j++ {
			if strings.IndexByte(withValue, a[j]) >= 0 {
				if j == len(a)-1 {
					i++
				}
				break
			}
		}
	}
	if i >= len(args) {
		return "", "", errors.New("no destination")
	}
	if i+1 >= len(args) {
		return "", "", errors.New("no remote command: this fake runs no interactive session")
	}
	return args[i], strings.Join(args[i+1:], " "), nil
}

// unrooting writes what a node command printed with the node's root taken off its paths again, a line at a time,
// so a path the payload reads back from the node is the host path it would be on a real node.
type unrooting struct {
	w        io.Writer
	from, to string
	pending  []byte
}

func (u *unrooting) Write(p []byte) (int, error) {
	u.pending = append(u.pending, p...)
	for {
		i := bytes.IndexByte(u.pending, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := bytes.ReplaceAll(u.pending[:i+1], []byte(u.from), []byte(u.to))
		if _, err := u.w.Write(line); err != nil {
			return 0, err
		}
		u.pending = u.pending[i+1:]
	}
}

func (u *unrooting) flush() {
	if len(u.pending) > 0 {
		_, _ = u.w.Write(bytes.ReplaceAll(u.pending, []byte(u.from), []byte(u.to)))
		u.pending = nil
	}
}

// fakeRsync pushes one host directory to the node as rsync does: a source ending in / copies its contents into the
// destination, one without copies the directory itself into it; the destination directory is created only when its
// parent exists (or with --mkpath); --delete leaves nothing the source lacks.
func fakeRsync(root string, args []string) int {
	appendJSON(filepath.Join(root, "rsync.jsonl"), args)
	appendLine(filepath.Join(root, "events"), "rsync")
	flags, positional := parseRsync(args)
	if exists(filepath.Join(root, "node-down")) {
		_, _ = fmt.Fprintln(os.Stderr, "rsync: connection unexpectedly closed (0 bytes received so far) [sender]")
		return 12
	}
	if len(positional) != 2 {
		_, _ = fmt.Fprintln(os.Stderr, "fake rsync: want one source and one destination")
		return 1
	}
	src := positional[0]
	host, path, ok := strings.Cut(positional[1], ":")
	alias, _ := os.ReadFile(filepath.Join(root, "node-alias"))
	if !ok || host != strings.TrimSpace(string(alias)) || !filepath.IsAbs(path) {
		_, _ = fmt.Fprintln(os.Stderr, "fake rsync: only a push to the node at an absolute path is modelled")
		return 1
	}
	target := nodeRoot(root) + filepath.Clean(path)
	if !strings.HasSuffix(src, "/") {
		target = filepath.Join(target, filepath.Base(src))
	}
	parent := filepath.Dir(target)
	if !strings.HasSuffix(src, "/") {
		parent = filepath.Dir(parent)
	}
	if !exists(parent) && !flags["mkpath"] {
		_, _ = fmt.Fprintf(os.Stderr, "rsync: [Receiver] mkdir %q failed: No such file or directory (2)\n", path)
		return 11
	}
	if flags["delete"] {
		_ = os.RemoveAll(target)
	}
	if err := copyTree(filepath.Clean(src), target); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "fake rsync: "+err.Error())
		return 23
	}
	printRsyncStats(root, flags)
	return 0
}

// printRsyncStats prints on stdout, as rsync does under --stats, the totals of the transfer: the bytes sent are the
// number in R/rsync-sent, its digits grouped by commas unless the numbers were asked for plain. Without --stats rsync
// prints nothing, and so does the fake.
func printRsyncStats(root string, flags map[string]bool) {
	if !flags["stats"] {
		return
	}
	raw, _ := os.ReadFile(filepath.Join(root, "rsync-sent"))
	sent := strings.TrimSpace(string(raw))
	if !flags["no-human-readable"] && !flags["no-h"] {
		for at := len(sent) - 3; at > 0; at -= 3 {
			sent = sent[:at] + "," + sent[at:]
		}
	}
	_, _ = fmt.Printf("\nNumber of files: 4 (reg: 2, dir: 2)\nNumber of created files: 3 (reg: 2, dir: 1)\n"+
		"Number of deleted files: 0\nNumber of regular files transferred: 2\nTotal file size: 46 bytes\n"+
		"Total transferred file size: 46 bytes\nLiteral data: 46 bytes\nMatched data: 0 bytes\nFile list size: 0\n"+
		"File list generation time: 0.001 seconds\nFile list transfer time: 0.000 seconds\n"+
		"Total bytes sent: %s\nTotal bytes received: 73\n\n"+
		"sent %s bytes  received 73 bytes  614.00 bytes/sec\ntotal size is 46  speedup is 0.01\n", sent, sent)
}

// parseRsync returns the flags rsync was given by name (a short cluster's letters, a long option's name) and its
// positional words.
func parseRsync(args []string) (map[string]bool, []string) {
	shortValue := "efTMB"
	longValue := []string{"exclude", "include", "filter", "rsh", "rsync-path", "chmod", "chown", "timeout",
		"contimeout", "temp-dir", "partial-dir", "log-file", "info", "debug", "remote-option", "exclude-from",
		"include-from", "files-from", "compare-dest", "copy-dest", "link-dest", "backup-dir", "suffix", "max-size",
		"min-size", "bwlimit", "port", "sockopts", "outbuf", "iconv", "usermap", "groupmap", "block-size",
		"checksum-choice", "compress-choice", "compress-level"}
	flags := map[string]bool{}
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			positional = append(positional, args[i+1:]...)
			return flags, positional
		case strings.HasPrefix(a, "--"):
			name, _, inline := strings.Cut(a[2:], "=")
			flags[name] = true
			if !inline && slices.Contains(longValue, name) {
				i++
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			for j := 1; j < len(a); j++ {
				flags[string(a[j])] = true
				if strings.IndexByte(shortValue, a[j]) >= 0 {
					if j == len(a)-1 {
						i++
					}
					break
				}
			}
		default:
			positional = append(positional, a)
		}
	}
	return flags, positional
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if err := os.MkdirAll(to, 0o700); err != nil {
				return err
			}
			return os.Chmod(to, info.Mode().Perm())
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, to)
		default:
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(to, raw, info.Mode().Perm())
		}
	})
}

// fakePodman is one machine's podman: its state under R/<side>-podman (calls.jsonl, images/<id>, containers/<name>,
// running/<name>), every call also an "<side> podman <verb>" line of R/events. The host knows its image ref and
// that image's ID (image-ref, image-id); the node knows only the images loaded into it. A check exec writes its
// output, records what it saw in its workdir, and exits check-exit (default 0), or with check-hang waits for its
// container's removal.
type fakePodman struct{ root, side string }

func (p fakePodman) state(name ...string) string {
	return filepath.Join(append([]string{p.root, p.side + "-podman"}, name...)...)
}

func (p fakePodman) fail(code int, format string, args ...any) int {
	_, _ = fmt.Fprintf(os.Stderr, "Error: "+format+"\n", args...)
	return code
}

func (p fakePodman) run(args []string) int {
	for _, dir := range []string{"images", "containers", "running"} {
		_ = os.MkdirAll(p.state(dir), 0o700)
	}
	appendJSON(p.state("calls.jsonl"), args)
	verb := ""
	if len(args) > 0 {
		verb = args[0]
	}
	if verb == "image" || verb == "container" {
		if len(args) > 1 {
			verb += " " + args[1]
		}
	}
	event := verb
	if verb == "image load" || verb == "image save" || (strings.HasPrefix(verb, "container ") && verb != "container exists") {
		event = strings.SplitN(verb, " ", 2)[1]
	}
	appendLine(filepath.Join(p.root, "events"), p.side+" podman "+event)
	switch verb {
	case "info":
		fmt.Println(`{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}`)
		return 0
	case "image exists":
		if len(args) > 2 && p.knows(args[len(args)-1]) {
			return 0
		}
		return 1
	case "image inspect":
		return p.inspectImage(args[2:])
	case "image rm":
		return 0
	case "save", "image save":
		return p.save(args)
	case "load", "image load":
		return p.load(args)
	case "create", "container create":
		return p.create(args)
	case "start", "container start":
		return p.start(args)
	case "inspect", "container inspect":
		return p.inspect(args)
	case "container exists":
		if len(args) > 2 && exists(p.state("containers", args[len(args)-1])) {
			return 0
		}
		return 1
	case "exec", "container exec":
		return p.exec(args)
	case "rm", "container rm":
		return p.rm(args)
	case "ps", "container ps", "container ls", "container list":
		return p.ps(args)
	case "kill", "stop", "container kill", "container stop":
		for _, name := range positionalAfter(args, 1, []string{"--signal", "-s", "--time", "-t"}) {
			_ = os.Remove(p.state("running", name))
		}
		return 0
	}
	return p.fail(125, "fake %s podman: unmodelled command %q", p.side, args)
}

// knows reports an image this machine holds, by its ID (with or without sha256:) or, on the host, by its ref.
func (p fakePodman) knows(image string) bool {
	id := strings.TrimPrefix(image, "sha256:")
	if p.side == "host" {
		ref, _ := os.ReadFile(p.state("image-ref"))
		hostID, _ := os.ReadFile(p.state("image-id"))
		return image == strings.TrimSpace(string(ref)) || (id != "" && id == strings.TrimSpace(string(hostID)))
	}
	return id != "" && !strings.ContainsAny(id, "/:@") && exists(p.state("images", id))
}

func (p fakePodman) imageID(image string) string {
	if p.side == "host" {
		raw, _ := os.ReadFile(p.state("image-id"))
		return strings.TrimSpace(string(raw))
	}
	return strings.TrimPrefix(image, "sha256:")
}

func (p fakePodman) inspectImage(args []string) int {
	format := flagValue(args, "--format", "-f")
	names := positionalAfter(args, 0, []string{"--format", "-f", "--type", "-t"})
	if len(names) != 1 || !p.knows(names[0]) {
		return p.fail(125, "%v: image not known", names)
	}
	id := p.imageID(names[0])
	if format == "{{.Id}}" || format == "{{.ID}}" {
		fmt.Println(id)
		return 0
	}
	fmt.Printf("[{\"Id\":%q}]\n", id)
	return 0
}

func (p fakePodman) save(args []string) int {
	start := 1
	if args[0] == "image" {
		start = 2
	}
	names := positionalAfter(args, start, []string{"--output", "-o", "--format"})
	if p.side != "host" || len(names) != 1 || !p.knows(names[0]) {
		return p.fail(125, "fake %s podman: save %v: image not known", p.side, names)
	}
	archive := fakeImageHeader + p.imageID(names[0]) + "\n" + strings.Repeat("layer\n", 64)
	if out := flagValue(args, "--output", "-o"); out != "" && out != "/dev/stdout" && out != "-" {
		if err := os.WriteFile(out, []byte(archive), 0o600); err != nil {
			return p.fail(125, "%v", err)
		}
		return 0
	}
	_, _ = os.Stdout.WriteString(archive)
	return 0
}

func (p fakePodman) load(args []string) int {
	var raw []byte
	var err error
	if in := flagValue(args, "--input", "-i"); in != "" && in != "-" && in != "/dev/stdin" {
		raw, err = os.ReadFile(in)
	} else {
		raw, err = io.ReadAll(os.Stdin)
	}
	if err != nil {
		return p.fail(125, "%v", err)
	}
	header, _, _ := strings.Cut(string(raw), "\n")
	id, ok := strings.CutPrefix(header, fakeImageHeader)
	if !ok || id == "" {
		return p.fail(125, "payload does not match any of the supported image formats")
	}
	if err := os.WriteFile(p.state("images", id), nil, 0o600); err != nil {
		return p.fail(125, "%v", err)
	}
	fmt.Println("Loaded image: sha256:" + id)
	return 0
}

// create needs a known image and an existing source for every bind mount, as podman does.
func (p fakePodman) create(args []string) int {
	name := flagValue(args, "--name")
	if name == "" {
		return p.fail(125, "fake podman: a run's container is created by name")
	}
	image := false
	for _, a := range args {
		if strings.Contains(a, "@sha256:") && !p.knows(a) {
			return p.fail(125, "%s: image not known", a)
		}
		if p.knows(a) {
			image = true
		}
	}
	if !image {
		return p.fail(125, "fake %s podman: create names no image this machine holds", p.side)
	}
	for i, a := range args {
		volume := ""
		switch {
		case (a == "--volume" || a == "-v") && i+1 < len(args):
			volume = args[i+1]
		case strings.HasPrefix(a, "--volume="):
			volume = strings.TrimPrefix(a, "--volume=")
		}
		if src, _, _ := strings.Cut(volume, ":"); filepath.IsAbs(src) && !exists(src) {
			return p.fail(125, "statfs %s: no such file or directory", src)
		}
	}
	if exists(p.state("containers", name)) {
		return p.fail(125, "the container name %q is already in use", name)
	}
	raw, _ := json.Marshal(map[string]any{"created": time.Now().Unix(), "args": args})
	if err := os.WriteFile(p.state("containers", name), raw, 0o600); err != nil {
		return p.fail(125, "%v", err)
	}
	return 0
}

func (p fakePodman) start(args []string) int {
	name := args[len(args)-1]
	if !exists(p.state("containers", name)) {
		return p.fail(125, "no container with name or ID %q found", name)
	}
	_ = os.WriteFile(p.state("running", name), nil, 0o600)
	if !slices.Contains(args, "--attach") && !slices.Contains(args, "-a") {
		fmt.Println(name)
		return 0
	}
	deadline := time.Now().Add(fakeBound)
	for exists(p.state("running", name)) && exists(p.state("containers", name)) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond) //nolint:forbidigo // a separate fake process polls its container's file
	}
	return 0
}

func (p fakePodman) inspect(args []string) int {
	if args[0] == "inspect" && flagValue(args, "--type", "-t") == "image" {
		return p.inspectImage(args[1:])
	}
	names := positionalAfter(args, 1, []string{"--format", "-f", "--type", "-t"})
	if args[0] == "container" {
		names = positionalAfter(args, 2, []string{"--format", "-f"})
	}
	if len(names) != 1 || !exists(p.state("containers", names[0])) {
		fmt.Println("[]")
		return p.fail(125, "no such object: %v", names)
	}
	name := names[0]
	running := exists(p.state("running", name))
	status := "created"
	if running {
		status = "running"
	}
	format := flagValue(args, "--format", "-f")
	if format != "" && format != "json" {
		fmt.Println(strings.NewReplacer("{{.State.Running}}", strconv.FormatBool(running), "{{.State.Pid}}", "4242",
			"{{.State.Status}}", status, "{{.Id}}", name, "{{.Name}}", name).Replace(format))
		return 0
	}
	fmt.Printf("[{\"Id\":%q,\"Name\":%q,\"State\":{\"Running\":%t,\"Status\":%q,\"Pid\":4242},\"Config\":{\"Labels\":{}}}]\n",
		name, name, running, status)
	return 0
}

// execRecord is one podman exec as the check's container received it.
type execRecord struct {
	Workdir string   `json:"workdir"`
	Env     []string `json:"env"`
	Argv    []string `json:"argv"`
	Saw     string   `json:"saw"`
}

func (p fakePodman) exec(args []string) int {
	i := 1
	if args[0] == "container" {
		i = 2
	}
	var rec execRecord
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		a := args[i]
		switch {
		case (a == "--workdir" || a == "-w") && i+1 < len(args):
			i++
			rec.Workdir = args[i]
		case strings.HasPrefix(a, "--workdir="):
			rec.Workdir = strings.TrimPrefix(a, "--workdir=")
		case (a == "--env" || a == "-e") && i+1 < len(args):
			i++
			rec.Env = append(rec.Env, args[i])
		case strings.HasPrefix(a, "--env="):
			rec.Env = append(rec.Env, strings.TrimPrefix(a, "--env="))
		case (a == "--user" || a == "-u") && i+1 < len(args):
			i++
		case a == "--interactive" || a == "-i" || a == "--tty" || a == "-t":
		default:
			return p.fail(125, "fake podman exec: unmodelled option %q", a)
		}
	}
	if i >= len(args) {
		return p.fail(125, "exec names no container")
	}
	name := args[i]
	rec.Argv = append([]string{}, args[i+1:]...)
	if !exists(p.state("running", name)) {
		return p.fail(125, "can only create exec sessions on running containers: container state improper")
	}
	if raw, err := os.ReadFile(filepath.Join(rec.Workdir, "marker.txt")); err == nil {
		rec.Saw = string(raw)
	}
	appendJSON(p.state("execs.jsonl"), rec)
	_ = os.WriteFile(p.state("exec-entered"), nil, 0o600)
	fmt.Println("fixture check output")
	_, _ = fmt.Fprintln(os.Stderr, "fixture check diagnostics")
	if exists(p.state("check-hang")) {
		deadline := time.Now().Add(fakeBound)
		for exists(p.state("containers", name)) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond) //nolint:forbidigo // a separate fake process polls its container's file
		}
		return 137
	}
	code := 0
	if raw, err := os.ReadFile(p.state("check-exit")); err == nil {
		code, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
	}
	return code
}

func (p fakePodman) rm(args []string) int {
	start := 1
	if args[0] == "container" {
		start = 2
	}
	ignore := false
	var names []string
	for i := start; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--ignore" || a == "-i":
			ignore = true
		case (a == "--time" || a == "-t") && i+1 < len(args):
			i++
		case strings.HasPrefix(a, "-"):
			if strings.Contains(a, "i") && !strings.HasPrefix(a, "--") {
				ignore = true
			}
		default:
			names = append(names, a)
		}
	}
	for _, name := range names {
		if !exists(p.state("containers", name)) {
			if ignore {
				continue
			}
			return p.fail(1, "no container with ID or name %q found: no such container", name)
		}
		_ = os.Remove(p.state("running", name))
		_ = os.Remove(p.state("containers", name))
	}
	return 0
}

// ps lists the containers with their creation time, honouring a name (substring, ^ and $ anchors) and an until
// filter (a Go duration or a Unix time) as podman does; any other filter is ignored.
func (p fakePodman) ps(args []string) int {
	entries, _ := os.ReadDir(p.state("containers"))
	type listed struct {
		ID        string   `json:"Id"`
		Names     []string `json:"Names"`
		Created   int64    `json:"Created"`
		CreatedAt string   `json:"CreatedAt"`
		State     string   `json:"State"`
	}
	var out []listed
	for _, e := range entries {
		raw, _ := os.ReadFile(p.state("containers", e.Name()))
		var c struct{ Created int64 }
		_ = json.Unmarshal(raw, &c)
		if !psMatches(args, e.Name(), c.Created) {
			continue
		}
		state := "created"
		if exists(p.state("running", e.Name())) {
			state = "running"
		}
		out = append(out, listed{ID: e.Name(), Names: []string{e.Name()}, Created: c.Created,
			CreatedAt: time.Unix(c.Created, 0).UTC().Format("2006-01-02 15:04:05 -0700 MST"), State: state})
	}
	format := flagValue(args, "--format")
	if format == "json" || format == "{{json .}}" {
		if out == nil {
			out = []listed{}
		}
		raw, _ := json.Marshal(out)
		fmt.Println(string(raw))
		return 0
	}
	for _, c := range out {
		fmt.Println(c.Names[0])
	}
	return 0
}

func psMatches(args []string, name string, created int64) bool {
	for i, a := range args {
		filter := ""
		switch {
		case (a == "--filter" || a == "-f") && i+1 < len(args):
			filter = args[i+1]
		case strings.HasPrefix(a, "--filter="):
			filter = strings.TrimPrefix(a, "--filter=")
		default:
			continue
		}
		key, value, _ := strings.Cut(filter, "=")
		switch key {
		case "name":
			pattern := strings.TrimSuffix(strings.TrimPrefix(value, "^"), "$")
			if strings.HasPrefix(value, "^") && !strings.HasPrefix(name, strings.TrimSuffix(pattern, ".*")) {
				return false
			}
			if !strings.Contains(name, strings.TrimSuffix(pattern, ".*")) {
				return false
			}
		case "until":
			limit := time.Now()
			if d, err := time.ParseDuration(value); err == nil {
				limit = limit.Add(-d)
			} else if s, err := strconv.ParseInt(value, 10, 64); err == nil {
				limit = time.Unix(s, 0)
			}
			if created >= limit.Unix() {
				return false
			}
		}
	}
	return true
}

// flagValue is the value of the first of names given, as "--name value" or "--name=value"; empty when none is.
func flagValue(args []string, names ...string) string {
	for i, a := range args {
		for _, n := range names {
			if a == n && i+1 < len(args) {
				return args[i+1]
			}
			if v, ok := strings.CutPrefix(a, n+"="); ok && strings.HasPrefix(n, "--") {
				return v
			}
		}
	}
	return ""
}

// positionalAfter is args[start:] without options, skipping the value of every option in withValue.
func positionalAfter(args []string, start int, withValue []string) []string {
	var out []string
	for i := start; i < len(args); i++ {
		a := args[i]
		switch {
		case slices.Contains(withValue, a):
			i++
		case strings.HasPrefix(a, "-"):
		default:
			out = append(out, a)
		}
	}
	return out
}

// readLines is a fake's JSON-lines log decoded one value per line; an absent log is empty.
func readLines[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []T
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 1<<16), 1<<24)
	for scanner.Scan() {
		var v T
		if err := json.Unmarshal(scanner.Bytes(), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, scanner.Err()
}

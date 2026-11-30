#!/usr/bin/env bash
# Run as the account that owns the systemd user manager. Requires Python 3.
# FARO_SPIKE_HOME_TMPDIR can select a writable directory under the account home
# for the ProtectHome fixture (for example, a sandbox-writable checkout).
set -euo pipefail
export LC_ALL=C

if (( EUID == 0 )); then
    printf 'Run this spike as an unprivileged user.\n' >&2
    exit 1
fi

python=$(command -v python3)
account_home=$(getent passwd "$EUID" | cut -d: -f6)
home_tmp=$(realpath -- "${FARO_SPIKE_HOME_TMPDIR:-$account_home}")
tmp=$(realpath -- "${TMPDIR:-/tmp}")
if [[ $home_tmp != "$account_home" && $home_tmp != "$account_home/"* ]]; then
    printf 'FARO_SPIKE_HOME_TMPDIR must be inside %s.\n' "$account_home" >&2
    exit 1
fi
# The paths become systemd property values and one is a Unix socket address.
for path in "$tmp" "$home_tmp"; do
    case $path in
        *[[:space:]:%\"\\]*)
            printf 'Use simple paths for the spike temp directories: %s\n' "$path" >&2
            exit 1 ;;
    esac
done

scratch=$(mktemp -d -- "$tmp/faro-unit.XXXXXX")
home_scratch=
private_tmp_scratch=
listener=
listener_unit=
active_unit=
stop_unit() {
    busctl --user --timeout=5s call org.freedesktop.systemd1 /org/freedesktop/systemd1 \
        org.freedesktop.systemd1.Manager StopUnit ss "$1" replace >/dev/null 2>&1 || true
}
cleanup() {
    if [[ -n $active_unit ]]; then
        stop_unit "$active_unit"
    fi
    if [[ -n $listener ]]; then
        stop_unit "$listener_unit"
        wait "$listener" 2>/dev/null || true
    fi
    rm -rf -- "$scratch" "${home_scratch:-$scratch}" "${private_tmp_scratch:-$scratch}"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

home_scratch=$(TMPDIR="$home_tmp" mktemp -d -t faro-home.XXXXXX)
case $scratch in
    /tmp/*) private_tmp_scratch="$scratch" ;;
    *) private_tmp_scratch=$(TMPDIR=/tmp mktemp -d -t faro-tmp.XXXXXX) ;;
esac
mkdir -p -- "$scratch"/{locked/writable,hidden,overlay,source,target,shim,bin}
for dir in "$scratch"/{locked,locked/writable,hidden,overlay,source,target} "$home_scratch"; do
    printf '%s\n' "${dir##*/}" > "$dir/data"
done
printf 'host tmp sentinel\n' > "$private_tmp_scratch/tmp-host"
printf 'unrestricted\n' > "$scratch/control"
cat > "$scratch/bin/docker" <<'SH'
#!/bin/sh
printf 'fake docker reached\n'
SH
cat > "$scratch/shim/docker" <<'SH'
#!/bin/sh
printf 'docker: refused by Faro PATH shim\n' >&2
exit 126
SH
chmod +x -- "$scratch"/{bin,shim}/docker

runner=(systemd-run --user --wait --pipe --collect --expand-environment=no -p Type=exec -p TimeoutStartSec=10s)
host_userns=$("${runner[@]}" --description='Faro sandbox spike baseline' /usr/bin/readlink /proc/self/ns/user)

# Run the listeners in the manager's mount namespace so the Unix socket test
# does not depend on how the calling terminal's own sandbox mounted the fixture.
server=$(cat <<'PY'
import pathlib
import signal
import socket
import sys

root = pathlib.Path(sys.argv[1])
listeners = []
for family, address in [
    (socket.AF_UNIX, str(root / "hidden" / "sock")),
    (socket.AF_UNIX, str(root / "sock")),
    (socket.AF_INET, ("127.0.0.1", 0)),
]:
    server = socket.socket(family, socket.SOCK_STREAM)
    server.bind(address)
    server.listen(256)
    listeners.append(server)
(root / "port").write_text(str(listeners[-1].getsockname()[1]))
signal.pause()
PY
)
listener_unit="faro-unit-${scratch##*.}-listener.service"
"${runner[@]}" --unit="$listener_unit" --description='Faro sandbox spike listeners' -p RuntimeMaxSec=2min \
    "$python" -c "$server" "$scratch" >"$scratch/listener.log" 2>&1 &
listener=$!
for ((attempt = 0; attempt < 100; attempt++)); do
    [[ -s $scratch/port ]] && break
    kill -0 "$listener" 2>/dev/null || break
    sleep 0.05
done
if [[ ! -s $scratch/port ]]; then
    cat -- "$scratch/listener.log" >&2
    printf 'Could not start the probe listeners. Use a short TMPDIR for the Unix socket.\n' >&2
    exit 1
fi
port=$(<"$scratch/port")

printf 'Kernel %s, cgroup %s\n' "$(uname -r)" "$(stat -fc %T /sys/fs/cgroup)"
systemctl --version | sed -n '1p'
printf 'Baseline user namespace %s\n' "$host_userns"

# Carry the probe in argv so no probe executable or input file has to remain
# visible after PrivateTmp, TemporaryFileSystem or ProtectHome takes effect.
launch='import sys; exec(sys.argv[1])'
probe=$(cat <<'PY'
import ctypes
import errno
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile

_, _, case, mode, root, home, tmp, port, host_userns, *phase = sys.argv
root, home, tmp = Path(root), Path(home), Path(tmp)

def write(path):
    with path.open("r+b") as file:
        original = file.read(1)
        file.seek(0)
        file.write(original)

def temporary_write(directory):
    directory.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryFile(dir=directory) as file:
        file.write(b"probe")

def connect(family, address):
    with socket.socket(family, socket.SOCK_STREAM) as client:
        client.settimeout(0.4)
        client.connect(address)

def create_socket(family):
    with socket.socket(family, socket.SOCK_STREAM):
        pass

def docker(command):
    result = subprocess.run([command], capture_output=True, text=True, env={"PATH": os.environ["PATH"]})
    print(f"    {result.stdout.strip() or result.stderr.strip()}", flush=True)
    return result.returncode

def run(phase):
    matches = []
    controls = []
    restricted = mode == "test"

    def denied(expected):
        return expected if restricted else "OK"

    def check(label, action, expected="OK", control="OK"):
        try:
            observed = action()
            detail = observed = "OK" if observed is None else str(observed)
        except OSError as error:
            observed = errno.errorcode.get(error.errno, "TIMEOUT" if isinstance(error, TimeoutError) else "ERROR")
            detail = f"{observed} {error}"
        print(f"  {label}: {detail}", flush=True)
        matches.append(observed in (expected if isinstance(expected, tuple) else (expected,)))
        controls.append(observed == control)

    print(f"probe phase={phase}", flush=True)
    userns = os.readlink("/proc/self/ns/user")
    mountns = os.readlink("/proc/self/ns/mnt")
    uid_map = " / ".join(line.strip() for line in Path("/proc/self/uid_map").read_text().splitlines())
    print(f"  user={userns} mount={mountns} uid_map={uid_map}", flush=True)
    try:
        profile = Path("/proc/self/attr/apparmor/current").read_text().strip()
        print(f"  AppArmor: {profile}", flush=True)
    except OSError:
        pass

    if case in ("ReadOnlyPaths", "ReadWritePaths", "ReadWritePaths-alone", "step10"):
        lock = case != "ReadWritePaths-alone"
        carveout = case != "ReadOnlyPaths"
        check("read protected file", lambda: (root / "locked/data").read_text().strip(), "locked", "locked")
        check("write protected file", lambda: write(root / "locked/data"), denied("EROFS") if lock else "OK")
        check("write nested file", lambda: write(root / "locked/writable/data"),
              denied("EROFS") if not carveout else "OK")
        check("write outside file", lambda: write(root / "control"))
    if case in ("InaccessiblePaths", "step10"):
        check("read masked file", lambda: (root / "hidden/data").read_text().strip(),
              "EACCES" if restricted else "hidden", "hidden")
        check("write masked file", lambda: write(root / "hidden/data"), denied(("EACCES", "EROFS")))
        check("write outside file", lambda: write(root / "control"))
        check("connect masked socket", lambda: connect(socket.AF_UNIX, str(root / "hidden/sock")),
              denied(("EACCES", "ECONNREFUSED")))
        check("connect control socket", lambda: connect(socket.AF_UNIX, str(root / "sock")))
    if case == "TemporaryFileSystem":
        check("read covered file", lambda: (root / "overlay/data").read_text().strip(),
              "ENOENT" if restricted else "overlay", "overlay")
        check("write inside covered directory", lambda: temporary_write(root / "overlay"))
        check("write outside file", lambda: write(root / "control"))
    if case == "PrivateTmp":
        check("read host /tmp file", lambda: (tmp / "tmp-host").read_text().strip(),
              "ENOENT" if restricted else "host tmp sentinel", "host tmp sentinel")
        check("write inside /tmp", lambda: temporary_write(tmp))
        for directory in ("/tmp", "/var/tmp"):
            stat = os.stat(directory)
            print(f"  {directory} device:inode={stat.st_dev}:{stat.st_ino}", flush=True)
    if case in ("ProtectHome-read-only", "ProtectHome-tmpfs"):
        masked = case == "ProtectHome-tmpfs"
        check("read home file", lambda: (home / "data").read_text().strip(),
              "ENOENT" if masked and restricted else home.name, home.name)
        check("write home file", lambda: write(home / "data"), denied("ENOENT" if masked else "EROFS"))
        check("write in /tmp", lambda: temporary_write(tmp))
    if case == "NoNewPrivileges":
        prctl = ctypes.CDLL(None, use_errno=True).prctl
        check("PR_GET_NO_NEW_PRIVS", lambda: prctl(39, 0, 0, 0, 0), "1" if restricted else "0", "0")
        def clear():
            if prctl(38, 0, 0, 0, 0) < 0:
                number = ctypes.get_errno()
                raise OSError(number, os.strerror(number))
        check("PR_SET_NO_NEW_PRIVS(0)", clear, "EINVAL", "EINVAL")
        check("ordinary file write", lambda: write(root / "control"))
    if case == "PrivateUsers":
        check("user namespace compared to baseline", lambda: "same" if userns == host_userns else "different",
              "different" if restricted else "same", "same")
        check("retain access as the run user", lambda: write(root / "control"))
    if case == "BindReadOnlyPaths":
        check("read bind destination", lambda: (root / "target/data").read_text().strip(),
              "source" if restricted else "target", "target")
        check("write bind destination", lambda: write(root / "target/data"), denied("EROFS"))
        check("write bind source", lambda: write(root / "source/data"))
    if case == "RestrictAddressFamilies":
        for family in (socket.AF_INET, socket.AF_INET6, socket.AF_UNIX):
            check(f"socket({family.name})", lambda: create_socket(family),
                  denied("EAFNOSUPPORT") if family != socket.AF_UNIX else "OK")
        check("connect Unix socket", lambda: connect(socket.AF_UNIX, str(root / "sock")))
    if case in ("IPAddressDeny", "IPAddressAllow-localhost"):
        check("create IPv4 socket", lambda: create_socket(socket.AF_INET))
        check("connect to TCP listener on 127.0.0.1", lambda: connect(socket.AF_INET, ("127.0.0.1", int(port))),
              denied(("TIMEOUT", "EACCES", "EPERM")) if case == "IPAddressDeny" else "OK")
        check("connect control Unix socket", lambda: connect(socket.AF_UNIX, str(root / "sock")))
    filesystem_ignored = all(controls) and not all(matches)
    if case in ("PATH-shim", "step10"):
        filesystem_checks = len(matches)
        check("PATH lookup of docker", lambda: docker("docker"), "126" if restricted else "0", "0")
        check("direct execution of fake docker", lambda: docker(str(root / "bin/docker")), "0", "0")
        if case == "step10" and filesystem_ignored and all(matches[filesystem_checks:]):
            return 12

    if all(matches):
        return 0
    return 10 if all(controls) else 11

if phase:
    result = run("after-exec")
    sys.exit(result if result == int(phase[0]) else 11)
result = run("service")
pid = os.fork()
if pid == 0:
    child_result = run("fork")
    os.execv(sys.executable, [sys.executable, "-c", "import sys; exec(sys.argv[1])", *sys.argv[1:], str(child_result)])
_, status = os.waitpid(pid, 0)
after_exec = os.waitstatus_to_exitcode(status)
# The exec'd child also checks its result against the pre-exec result below.
sys.exit(result if after_exec == result else 11)
PY
)

index=0
inconclusive=0
run_unit() {
    local test=$1 mode=$2 variant=$3 unit_path=$4
    shift 4
    local status=0 output result
    index=$((index + 1))
    active_unit="faro-unit-${scratch##*.}-$index.service"
    printf '\n=== %s [%s] ===\n' "$test" "$variant"
    if (( $# )); then
        printf ' %q' "$@"
        printf '\n'
    fi
    output=$(timeout 20s "${runner[@]}" --unit="$active_unit" --description="Faro sandbox spike $test" \
        -p RuntimeMaxSec=10s --setenv="PATH=$unit_path" "$@" \
        "$python" -c "$launch" "$probe" "$test" "$mode" "$scratch" "$home_scratch" \
        "$private_tmp_scratch" "$port" "$host_userns" 2>&1) || status=$?
    local unit=$active_unit
    if (( status == 124 )); then
        stop_unit "$unit"
    fi
    active_unit=
    printf '%s\n' "$output"
    case $status in
        0)
            case $mode in
                control) result='control passed' ;;
                test) result='works' ;;
            esac ;;
        10) result='silently ignored (same outcome as control)' ;;
        12) result='filesystem properties silently ignored, PATH shim works' ;;
        124) result='inconclusive (runner timed out)' ;;
        *)
            if [[ $output == *'probe phase=service'* ]]; then
                result='inconclusive (probe failed or mixed outcomes)'
            else
                result='unit fails to start'
                journalctl --user --unit="$unit" --no-pager -n 8 -o cat || true
            fi ;;
    esac
    printf 'VERDICT %s [%s]: %s (runner exit %s)\n' "$test" "$variant" "$result" "$status"
    if [[ $mode == control && $status != 0 || $result == inconclusive* ]]; then
        inconclusive=1
    fi
}

matrix() {
    local test=$1
    shift
    run_unit "$test" control unset "$scratch/bin"
    run_unit "$test" test 'PrivateUsers unset' "$scratch/bin" "$@"
    run_unit "$test" test 'PrivateUsers=yes' "$scratch/bin" -p PrivateUsers=yes "$@"
    run_unit "$test" test 'PrivateUsers=no' "$scratch/bin" -p PrivateUsers=no "$@"
}

matrix ReadOnlyPaths -p "ReadOnlyPaths=$scratch/locked"
matrix ReadWritePaths -p "ReadOnlyPaths=$scratch/locked" -p "ReadWritePaths=$scratch/locked/writable"
run_unit ReadWritePaths-alone control 'no read-only parent' "$scratch/bin" -p "ReadWritePaths=$scratch/locked/writable"
matrix InaccessiblePaths -p "InaccessiblePaths=$scratch/hidden/data $scratch/hidden/sock"
matrix TemporaryFileSystem -p "TemporaryFileSystem=$scratch/overlay:rw,mode=1777"
matrix PrivateTmp -p PrivateTmp=yes
matrix ProtectHome-read-only -p ProtectHome=read-only
matrix ProtectHome-tmpfs -p ProtectHome=tmpfs
matrix NoNewPrivileges -p NoNewPrivileges=yes
run_unit PrivateUsers test 'PrivateUsers=yes' "$scratch/bin" -p PrivateUsers=yes
run_unit PrivateUsers control 'PrivateUsers=no' "$scratch/bin" -p PrivateUsers=no
matrix BindReadOnlyPaths -p "BindReadOnlyPaths=$scratch/source:$scratch/target"
matrix RestrictAddressFamilies -p RestrictAddressFamilies=AF_UNIX
matrix IPAddressDeny -p IPAddressDeny=any
run_unit IPAddressAllow-localhost test 'deny any with loopback exception' "$scratch/bin" \
    -p IPAddressDeny=any -p IPAddressAllow=localhost
run_unit PATH-shim control 'shim absent' "$scratch/bin"
run_unit PATH-shim test 'shim first' "$scratch/shim:$scratch/bin"
step10=(-p "ReadOnlyPaths=$scratch/locked" -p "ReadWritePaths=$scratch/locked/writable"
        -p "InaccessiblePaths=$scratch/hidden/data $scratch/hidden/sock")
run_unit step10 test 'combined, PrivateUsers unset' "$scratch/shim:$scratch/bin" "${step10[@]}"
run_unit step10 test 'combined, PrivateUsers=yes' "$scratch/shim:$scratch/bin" -p PrivateUsers=yes "${step10[@]}"
exit "$inconclusive"

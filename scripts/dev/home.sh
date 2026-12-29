#!/bin/bash
# The Mac entry selects a checkout over SSH before running this script.
set -euo pipefail
if [[ $(uname -s) != Linux ]]; then
    echo 'Run on the registered Linux node. From Mac, use ./remote.sh build dev ...' >&2
    exit 78
fi
cd "$(git rev-parse --show-toplevel)"
usage() {
    echo 'powerx-build dev [--target NAME] status [--json] | update|rollback|sync backend|web-admin' >&2
    echo 'powerx-build dev restore backend|web-admin BASELINE_SHA256 UPDATE_ARCHIVE [UPDATE_ARCHIVE ...]' >&2
    exit 2
}
target=
if [[ ${1:-} == --target ]]; then
    [[ ${2:-} =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$ ]] || usage
    target=$2
    shift 2
fi
case ${1:-} in
    status) [[ $# == 1 || ( $# == 2 && $2 == --json ) ]] || usage ;;
    update|rollback|sync) [[ $# == 2 && ( $2 == backend || $2 == web-admin ) ]] || usage ;;
    restore)
        [[ $# -ge 4 && ( $2 == backend || $2 == web-admin ) && $3 =~ ^[0-9a-f]{64}$ ]] || usage
        for name in "${@:4}"; do
            [[ $name =~ ^[0-9]{8}-[0-9]{6}-dev-[0-9a-f]{32}$ ]] || usage
        done ;;
    *) usage ;;
esac
# Select with the reviewed checkout first. Never execute an unverified copy.
resolve_target() {
    /usr/bin/python3 -IB scripts/dev/home_dev.py --resolve-target "$target"
}
binding=$(resolve_target)
mapfile -t fields <<<"$binding"
[[ ${#fields[@]} == 5 && "${fields[4]}" == "$(hostname)" ]] || { echo 'Wrong development host' >&2; exit 78; }
tool=${fields[0]}
node=${fields[1]}
build_root=${fields[2]}
bound=(--binding "$node" "${fields[3]}")
# Do not call an old installed "status" that might create a disposable container.
digest=$(shasum -a 256 scripts/dev/home_dev.py | cut -d' ' -f1)
check_switcher() {
    local installed
    installed=$(sha256sum "$tool")
    [[ $installed == "$digest  $tool" ]] || {
        echo 'Installed switcher differs from this checkout. Check the installed version first.' >&2
        exit 1
    }
}
check_switcher
if [[ $1 == status || $1 == sync ]]; then
    python3 -IB "$tool" "${bound[@]}" "$@"
    exit
fi

before=$(python3 -IB "$tool" "${bound[@]}" status)
printf '%s\n' "$before"
state=$(awk '$1 == "state_sha256" {print $2}' <<<"$before")
[[ $state =~ ^[0-9a-f]{64}$ ]] || exit 1
plugins=$(awk '$1 == "plugins_sha256" {print $2}' <<<"$before")
[[ $plugins =~ ^[0-9a-f]{64}$ ]] || exit 1
args=("$1" "$2" "$state" "$plugins")
if [[ $1 == restore ]]; then
    args+=("${@:3}")
fi
if [[ $1 == update ]]; then
    build=dev-build
    if [[ $2 == web-admin ]]; then build=dev-web-build; fi
    log=$(mktemp)
    trap 'rm -f "$log"' EXIT
    "$HOME/.local/bin/powerx-build" --target "$node" "$build" 2>&1 | tee "$log"
    path=$(sed -n 's/^XDocker artifacts: //p' "$log")
    legacy=$(sed -n 's/^Home artifacts: //p' "$log")
    if [[ -z $path ]]; then path=$legacy; fi
    sum=$(awk '/  (.*\/)?SHA256SUMS$/{print $1}' "$log")
    job=$(sed -nE 's/^XDocker task .*"job_id": "([a-f0-9]{32})".*/\1/p' "$log")
    if [[ $path != "$build_root"/artifacts-* || ! ${path##*/} =~ ^artifacts-[a-f0-9]{8}$ ||
          ( -n $legacy && $legacy != "$path" ) || $path == *$'\n'* ||
          ! $sum =~ ^[0-9a-f]{64}$ || ! $job =~ ^[a-f0-9]{32}$ ]]; then
        echo 'Missing or ambiguous build receipt. No switch was started.' >&2
        exit 1
    fi
    args+=("$path" "$sum" "$job")
    resource=$(sed -n '/^XDocker artifact resource:/p' "$log")
    if [[ -n $resource ]]; then
        if [[ ! $resource =~ ^XDocker\ artifact\ resource:\ ([a-f0-9]{32})$ ]]; then
            echo 'Invalid or ambiguous artifact resource. No switch was started.' >&2
            exit 1
        fi
        args+=("${BASH_REMATCH[1]}")
    fi
    [[ $(resolve_target) == "$binding" ]] || {
        echo 'PowerX runtime changed during build. Check the deployment before retrying.' >&2
        exit 1
    }
    check_switcher
fi

# A queued build can outlive its original instance state. The switcher checks
# the state digest again under its lock before consuming anything.
systemd-run --user --quiet --wait --collect --unit=powerx-dev-switch \
    --property=RuntimeMaxSec=420 --property=OnFailure=powerx-dev-recover.service \
    /usr/bin/python3 -IB "$tool" "${bound[@]}" "${args[@]}" || {
    journalctl --user -u powerx-dev-switch -n 12 --no-pager
    exit 1
}
python3 -IB "$tool" "${bound[@]}" status

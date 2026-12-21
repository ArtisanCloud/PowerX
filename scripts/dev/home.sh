#!/bin/bash
# Run from the Core checkout on Mac or the registered Home host.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
root=/data/runtime/powerx-home
tool=$root/home_dev.py
remote=(ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 home-pc-ubuntu)
on_home() {
    if [[ $(uname -s) == Linux && $(hostname -s) == home-pc-ubuntu ]]; then
        "$@"
    else
        "${remote[@]}" "$@"
    fi
}
usage() {
    echo 'powerx-build dev status [--json] | update|rollback|sync backend|web-admin' >&2
    echo 'powerx-build dev restore backend|web-admin BASELINE_SHA256 UPDATE_ARCHIVE [UPDATE_ARCHIVE ...]' >&2
    exit 2
}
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
# Do not call an old installed "status" that might create a disposable container.
digest=$(shasum -a 256 scripts/dev/home_dev.py | cut -d' ' -f1)
check_switcher() {
    local installed
    installed=$(on_home sha256sum "$tool")
    [[ $installed == "$digest  $tool" ]] || {
        echo 'Home switcher differs from this checkout. Check the installed version first.' >&2
        exit 1
    }
}
check_switcher
if [[ $1 == status || $1 == sync ]]; then
    on_home python3 -IB "$tool" "$@"
    exit
fi

before=$(on_home python3 -IB "$tool" status)
printf '%s\n' "$before"
state=$(awk '$1 == "state_sha256" {print $2}' <<<"$before")
[[ $state =~ ^[0-9a-f]{64}$ ]] || exit 1
args=("$1" "$2" "$state")
if [[ $1 == restore ]]; then
    args+=("${@:3}")
fi
if [[ $1 == update ]]; then
    build=dev-build
    if [[ $2 == web-admin ]]; then build=dev-web-build; fi
    log=$(mktemp)
    trap 'rm -f "$log"' EXIT
    "$HOME/.local/bin/powerx-build" "$build" 2>&1 | tee "$log"
    path=$(sed -n 's/^Home artifacts: //p' "$log")
    sum=$(awk '/  (.*\/)?SHA256SUMS$/{print $1}' "$log")
    job=$(sed -nE 's/^XDocker task .*"job_id": "([a-f0-9]{32})".*/\1/p' "$log")
    if [[ ! $path =~ ^/data/runtime/home-build-[0-9]+/artifacts-[a-f0-9]{8}$ ||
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
    check_switcher
fi

# A queued build can outlive its original instance state. The switcher checks
# the state digest again under its lock before consuming anything.
on_home systemd-run --user --quiet --wait --collect --unit=powerx-dev-switch \
    --property=RuntimeMaxSec=420 --property=OnFailure=powerx-dev-recover.service \
    /usr/bin/python3 -IB "$tool" "${args[@]}" || {
    on_home journalctl --user -u powerx-dev-switch -n 12 --no-pager
    exit 1
}
on_home python3 -IB "$tool" status

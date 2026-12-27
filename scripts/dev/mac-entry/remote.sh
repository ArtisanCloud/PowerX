#!/bin/bash
# Mac transport only. The repository and the build client both live on Home.
set -euo pipefail
usage() {
    echo 'Usage: ./remote.sh [--tree NAME] status | shell | cmd PROGRAM [ARG ...] | build [ARG ...]'
    echo '       powerx-build [--tree NAME] [ARG ...]    (also powerx-home)'
}
tree=
if [[ ${1:-} == --tree ]]; then
    [[ ${2:-} =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { usage >&2; exit 2; }
    tree=$2
    shift 2
fi
case ${0##*/} in
    powerx-build|powerx-home) action=build ;;
    *)
        action=${1-status}
        if (( $# )); then shift; fi
        case $action in
            help|-h|--help) usage; exit 0 ;;
            status|shell) (( $# == 0 )) || { usage >&2; exit 2; } ;;
            cmd) (( $# )) || { usage >&2; exit 2; } ;;
            build) ;;
            *) usage >&2; exit 2 ;;
        esac ;;
esac

# Keep stdin available for scripts and patches. SSH passes one string to the
# login shell, so single-quote each argument, including empty arguments.
# macOS Bash 3.2 can misparse case patterns inside a $() heredoc.
IFS= read -r -d '' remote <<'REMOTE' || [[ -n $remote ]]
set -euo pipefail
fail() { echo "PowerX: $1" >&2; exit 78; }
[[ $(uname -s) == Linux && $(hostname -s) == home-pc-ubuntu ]] || fail 'unexpected Home host'
export PATH="$HOME/.local/bin:$PATH"
main=/data/workspace/X/PowerX/Core/PowerX
tree=$1
action=$2
shift 2
cd -P "$main" || fail 'missing Core checkout'
[[ $PWD == "$main" && $(git rev-parse --show-toplevel) == "$main" &&
   $(git rev-parse --absolute-git-dir) == "$main/.git" &&
   $(git branch --show-current) == develop ]] || fail 'expected Core develop in the main checkout'
case $(git remote get-url origin) in
    https://github.com/ArtisanCloud/PowerX.git|git@github.com:ArtisanCloud/PowerX.git) ;;
    *) fail 'unexpected Core origin' ;;
esac
if [[ -n $tree ]]; then
    dir=/data/worktrees/PowerX/$tree
    git worktree list --porcelain | grep -Fx "worktree $dir" >/dev/null || fail 'unregistered task tree'
    cd -P "$dir" || fail 'missing task tree'
    branch=$(git branch --show-current)
    [[ $PWD == "$dir" && $(git rev-parse --show-toplevel) == "$dir" &&
       $(git rev-parse --path-format=absolute --git-common-dir) == "$main/.git" &&
       -n $branch && $branch != develop ]] || fail 'expected a Core task branch'
fi
case "$action" in
    status)
        printf '%s@%s %s\n' "$(id -un)" "$(hostname -s)" "$PWD"
        git rev-parse HEAD
        git --no-optional-locks status --short --branch
        git worktree list --porcelain ;;
    shell) exec /bin/bash --noprofile --norc ;;
    cmd) exec -- "$@" ;;
    build) exec "$HOME/.local/bin/powerx-build" "$@" ;;
    *) fail 'unknown action' ;;
esac
REMOTE
line='/bin/bash --noprofile --norc -c'
quote="'"
escaped="'\"'\"'"
for arg in "$remote" powerx-remote "$tree" "$action" "$@"; do
    line+=" '${arg//$quote/$escaped}'"
done
# Noninteractive status/build must not consume the caller's script.
opts=(-T)
case $action in
    status|build) opts+=(-n) ;;
    shell) if [[ -t 0 && -t 1 ]]; then opts=(-t); fi ;;
esac
exec ssh "${opts[@]}" -o BatchMode=yes -o StrictHostKeyChecking=yes -o UpdateHostKeys=no \
    -o ForwardAgent=no -o ClearAllForwardings=yes -o ConnectTimeout=10 \
    home-pc-ubuntu "$line"

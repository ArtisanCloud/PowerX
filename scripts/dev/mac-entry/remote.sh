#!/bin/bash
# Mac transport only. The repository and the build client both live on the registered Linux workstation.
set -euo pipefail
usage() {
    echo 'Usage: ./remote.sh [--target NODE] [--tree NAME] status | shell | cmd PROGRAM [ARG ...] | build [ARG ...]'
    echo '       powerx-build [--target NODE] [--tree NAME] [ARG ...]    (also powerx-home)'
}
tree=
target=
while (( $# )); do
    case $1 in
        --target)
            [[ -z $target && ${2:-} =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$ ]] || { usage >&2; exit 2; }
            target=$2 ;;
        --tree)
            [[ -z $tree && ${2:-} =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { usage >&2; exit 2; }
            tree=$2 ;;
        *) break ;;
    esac
    shift 2
done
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

# A dev target selects the same registered node on both sides of SSH.
if [[ $action == build && ${1:-} == dev && ${2:-} == --target ]]; then
    [[ ${3:-} =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$ &&
        ( -z $target || $target == "$3" ) ]] || { usage >&2; exit 2; }
    target=$3
fi
fail_config() { echo 'PowerX: check ~/.config/powerx/remotes (names, paths and private permissions)' >&2; exit 78; }
# No shell evaluation. The first row is the default. Hostname and SSH alias are independent.
config="$HOME/.config/powerx/remotes"
[[ -f $config && ! -L $config && -O $config ]] || fail_config
case $(uname -s) in
    Darwin) mode=$(stat -f %Lp "$config") ;;
    Linux) mode=$(stat -c %a "$config") ;;
    *) fail_config ;;
esac
[[ $mode == 600 || $mode == 400 ]] || fail_config
server=
while read -r name alias host checkout worktrees extra || [[ -n $name ]]; do
    [[ -n $name && $name != \#* ]] || continue
    [[ $name =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$ && -z $extra &&
       $alias =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ && $host =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ &&
       $checkout == /* && $worktrees == /* ]] || fail_config
    if [[ -z $target ]]; then target=$name; fi
    [[ $target == "$name" ]] || continue
    [[ -z $server ]] || fail_config
    server=$alias
    expected=$host
    main=$checkout
    trees=$worktrees
done < "$config"
[[ -n $server ]] || fail_config
if [[ $action == build && ${1:-} == dev && ${2:-} != --target ]]; then
    shift
    set -- dev --target "$target" "$@"
elif [[ $action == build && ${1:-} != dev ]]; then
    set -- --target "$target" "$@"
fi

# Keep stdin available for scripts and patches. SSH passes one string to the
# login shell, so single-quote each argument, including empty arguments.
# macOS Bash 3.2 can misparse case patterns inside a $() heredoc.
IFS= read -r -d '' remote <<'REMOTE' || [[ -n $remote ]]
set -euo pipefail
fail() { echo "PowerX: $1" >&2; exit 78; }
[[ $(uname -s) == Linux && $(hostname) == "$1" ]] || fail 'unexpected workstation'
export PATH="$HOME/.local/bin:$PATH"
main=$2
trees=$3
tree=$4
action=$5
shift 5
cd -P "$main" || fail 'missing Core checkout'
[[ $PWD == "$main" && $(git rev-parse --show-toplevel) == "$main" &&
   $(git rev-parse --absolute-git-dir) == "$main/.git" &&
   $(git branch --show-current) == develop ]] || fail 'expected Core develop in the main checkout'
case $(git remote get-url origin) in
    https://github.com/ArtisanCloud/PowerX.git|git@github.com:ArtisanCloud/PowerX.git) ;;
    *) fail 'unexpected Core origin' ;;
esac
if [[ -n $tree ]]; then
    dir=$trees/$tree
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
for arg in "$remote" powerx-remote "$expected" "$main" "$trees" "$tree" "$action" "$@"; do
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
    "$server" "$line"

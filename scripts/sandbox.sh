#!/usr/bin/env bash
# A throwaway playground for trying gitdrop by hand. Everything is local: no
# network, and none of your own repositories are touched.
#
#   scripts/sandbox.sh [DIR]            create it (default /tmp/gitdrop-sandbox)
#   scripts/sandbox.sh --remove [DIR]   unregister it from gitdrop and delete it
#
# DIR gets:
#   remote.git  a bare repository standing in for GitHub
#   repo        your clone: gitdrop set up, a limit of 3 commits a day
#   teammate    a second clone, to push commits "from someone else"
set -euo pipefail

marker=.gitdrop-sandbox
remove=false
if [[ ${1-} == --remove ]]; then
	remove=true
	shift
fi
dir=${1:-/tmp/gitdrop-sandbox}

if ! command -v gitdrop >/dev/null; then
	echo "sandbox: gitdrop is not on PATH; install it first: go install ./cmd/gitdrop" >&2
	exit 1
fi

if $remove; then
	if [[ ! -e $dir/$marker ]]; then
		echo "sandbox: $dir was not made by this script; not deleting it" >&2
		exit 1
	fi
	for clone in repo teammate; do
		if [[ -d $dir/$clone/.git ]]; then
			(cd "$dir/$clone" && gitdrop uninstall --purge --yes >/dev/null 2>&1) || true
		fi
	done
	rm -rf -- "$dir"
	echo "Removed $dir"
	exit 0
fi

if [[ -e $dir ]]; then
	echo "sandbox: $dir already exists; remove it first: $0 --remove $dir" >&2
	exit 1
fi
mkdir -p "$dir"
touch "$dir/$marker"
dir=$(cd "$dir" && pwd -P)

# clone <name> <user name> <email>: a clone of the sandbox remote with its own
# identity. Hooks stay inside the clone even if your global Git config sets
# core.hooksPath, and commits are never signed (no passphrase prompts).
clone() {
	git clone -q "$dir/remote.git" "$dir/$1" 2>/dev/null
	git -C "$dir/$1" config user.name "$2"
	git -C "$dir/$1" config user.email "$3"
	git -C "$dir/$1" config core.hooksPath .git/hooks
	git -C "$dir/$1" config commit.gpgsign false
	git -C "$dir/$1" config tag.gpgsign false
}

git init -q --bare -b main "$dir/remote.git"
clone repo "Sandbox You" you@sandbox.invalid
clone teammate "Sandbox Teammate" teammate@sandbox.invalid

# A first commit from a month ago, so it never counts toward today.
cd "$dir/repo"
echo "# gitdrop sandbox" >README.md
git add README.md
month_ago=$(date -u -d '30 days ago' +%Y-%m-%dT%H:%M:%SZ)
GIT_AUTHOR_DATE=$month_ago GIT_COMMITTER_DATE=$month_ago git commit -q -m "Start the sandbox"
git push -q -u origin main
git -C "$dir/teammate" pull -q

gitdrop setup >/dev/null
gitdrop limit 3 >/dev/null

cat <<EOF
Sandbox ready in $dir
  repo        your clone: gitdrop is set up, with a limit of 3 commits a day
  teammate    another clone, for pushing commits "from someone else"
  remote.git  stands in for GitHub

Start with:  cd $dir/repo
Then follow TESTING.md. To delete it:  scripts/sandbox.sh --remove $dir
EOF

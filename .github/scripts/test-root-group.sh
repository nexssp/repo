#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: $0 <sync|remote|local|check>" >&2
}

pattern_for() {
  case "$1" in
    sync) printf '%s' '^(TestSync|TestParseRemoteRefs)' ;;
    remote) printf '%s' '^(TestMaterialize|TestInitializeGit|TestGitRunner|TestRemoteCache|TestInspectGitHub|TestLatestGitHub|TestParseGitHub|TestNormalizeGitHub|TestSummarizeGitHub|TestGitHubModule)' ;;
    local) printf '%s' '^(TestCapabilities|TestUntrackedPaths|TestDiffRespects|TestPackSkips|TestCleanRepoPath|TestChangedPaths)|^TestParse$' ;;
    *) return 1 ;;
  esac
}

check_inventory() {
  local tests
  tests="$(go test -list '^Test' . | sed -n 's/^\(Test[^ ]*\)$/\1/p')"
  if [ -z "$tests" ]; then
    echo "::error::No root tests discovered; refusing to run an empty CI partition."
    exit 1
  fi
  local count=0
  for test in $tests; do
    local matches=0
    for group in sync remote local; do
      if printf '%s\n' "$test" | grep -Eq "$(pattern_for "$group")"; then
        matches=$((matches + 1))
      fi
    done
    if [ "$matches" -ne 1 ]; then
      echo "::error::Root test $test matches $matches CI groups; update .github/scripts/test-root-group.sh."
      exit 1
    fi
    count=$((count + 1))
  done
  echo "All $count root tests are assigned to exactly one CI group."
}

group="${1:-}"
if [ -z "$group" ]; then
  usage
  exit 2
fi

if [ "$group" = "check" ]; then
  check_inventory
  exit 0
fi

pattern="$(pattern_for "$group")" || {
  usage
  exit 2
}
echo "Running root test group: $group ($pattern)"
go test -count=1 -run "$pattern" .

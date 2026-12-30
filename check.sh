# part 1: the store and graph packages; part 2: the write log test ten times, alone and beside four busy loops
set -o pipefail; export CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'; O=$RUNNER_TEMP/store.txt; T=TestPerformanceReclaimBoundsTheLogUnderOverlappingAnnouncements
case $PART in
1) go test -trimpath -timeout 40m ./internal/graph/... > "$O" 2>&1; r=$?; grep -nE '^ *--- FAIL|^FAIL|^panic' "$O" | head -40; echo "RESULT graph and store exit $r after $((SECONDS / 60)) min"; exit $r ;;
2) go test -trimpath -c -o "$RUNNER_TEMP/s.test" ./internal/graph/store_sqlite/ || exit 1; cd internal/graph/store_sqlite; "$RUNNER_TEMP/s.test" -test.run "^$T\$" -test.count=10 -test.v -test.timeout 20m > "$O" 2>&1; r=$?; echo "RESULT alone exit $r pass $(grep -c '^--- PASS' "$O") fail $(grep -c '^--- FAIL' "$O")"
   P=; for i in 1 2 3 4; do (while :; do :; done) & P="$P $!"; done; "$RUNNER_TEMP/s.test" -test.run "^$T\$" -test.count=10 -test.v -test.timeout 20m > "$O.2" 2>&1; q=$?; kill $P; echo "RESULT busy exit $q pass $(grep -c '^--- PASS' "$O.2") fail $(grep -c '^--- FAIL' "$O.2")"; grep -hE 'MiB|_test.go:' "$O" "$O.2" | tail -30 | cut -c1-240; exit $r ;;
esac

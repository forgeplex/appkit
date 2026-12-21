#!/usr/bin/env bash
# Called inside test-db-local.sh so inherited credentials cannot select a database.
set -euo pipefail
: "${TEST_DATABASE_URL:?missing disposable database}"
export GOWORK=off GOFLAGS=
log=$(mktemp)
trap 'rm -f "$log"' EXIT
"${GO:-go}" test -race -count=1 -v ./internal/acceptance | tee "$log"
# A filtered or short test run can exit zero even when a required scenario
# never ran. Count only the outer package's top-level test results.
awk '
  /^[[:space:]]*--- SKIP:/ { print "Skipped scenario:", $0 > "/dev/stderr"; failed=1 }
  /^--- PASS:/ { passed[$3]=1 }
  END {
    count=split("TestCatalogExample TestManagedDomainAndSystem TestManagedSQLCAndDelivery TestManagedContractAssembly TestContractVersionMatrix TestDownstreamRPCMatrix TestOperationContract TestGeneratedBatch TestGeneratedPages TestSensitiveSearch TestPublicInspection TestGrantRedemption TestCompositionQuery TestExternalResultRecovery TestFactRecovery TestCompensationRestart TestDecisionRegister TestApplicationGuide TestUseCaseStarter TestCommandSnapshot TestWriteAndInboxLifecycle TestCrossProjectReuseAndUpgrade TestContractDSL TestDiagnosticReports TestManagedTaskProcessRecovery TestRelayCrashRecovery TestManagedConsumerMethods TestManagedCrossDomainEvent", required)
    for (i in required) if (!(required[i] in passed)) {
      print "Missing scenario:", required[i] > "/dev/stderr"
      failed=1
    }
    if (failed) exit 1
    print "Reference scenarios passed:", count
  }
' "$log"
for engine in sqlite duckdb; do
  bash scripts/test-localstore.sh "$engine"
  printf 'Embedded consumer passed: %s\n' "$engine"
done

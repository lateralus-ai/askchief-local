# Tests beyond `go test ./...` (which is all CI runs): TESTING.md.
.PHONY: test fuzz sqlserver matrix chaos soak compat-old
SOAK ?= 2h
FUZZTIME ?= 30s

test:
	go test -race -count=1 ./...
fuzz:
	FUZZTIME=$(FUZZTIME) test/fuzz.sh
sqlserver:
	test/sqlserver.sh
matrix:
	test/sqlserver.sh matrix
chaos:
	test/chaos/run.sh
soak:
	test/chaos/run.sh -soak $(SOAK)
compat-old:      # SQL Server 2012/2014/2016 on GCP VMs (PROJECT, ZONE; costs ~$1)
	scripts/compat-gcp.sh

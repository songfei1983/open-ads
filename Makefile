.PHONY: help demo build test lint vulnerability-check migration-check clean run-ssp run-dsp run-dmp infra-up infra-down retention-drills backup-expiry

GOVULNCHECK ?= govulncheck
GOLANGCI_LINT ?= golangci-lint

help:
	@printf '%s\n' \
		'Open Ads Build & Run targets:' \
		'  make analytics   Refresh the local ClickHouse dashboard' \
		'  make demo-report Show local campaign performance' \
		'  make demo        Start and seed a clean local sandbox' \
		'  make build       Build all three Go applications (ssp, dsp, dmp) into bin/' \
		'  make coverage    Report default statement coverage across five modules' \
		'  make coverage-integration  Report race coverage against isolated test services' \
		'  make test        Run tests across all five Go modules' \
		'  make lint        Lint all Go workspace modules, reporting all failures' \
		'  make lint-ssp    Lint one workspace module (replace ssp with its directory)' \
		'  make vulnerability-check Verify module checksums and scan all five modules (including tests)' \
		'  make migration-check Validate migration files and compose wiring' \
		'  make run-ssp     Run SSP application locally (port 8080)' \
		'  make run-dsp     Run DSP application locally (port 8081)' \
		'  make run-dmp     Run DMP application locally (port 8082)' \
		'  make infra-up    Start local development infrastructure (MariaDB, Valkey, ClickHouse)' \
		'  make infra-down  Stop local development infrastructure' \
		'  make clean       Remove compiled binaries'

build:
	@mkdir -p bin
	@echo "==> Building SSP..."
	cd ssp && go build -o ../bin/ssp ./cmd/ssp
	@echo "==> Building DSP..."
	cd dsp && go build -o ../bin/dsp ./cmd/dsp
	@echo "==> Building DMP..."
	cd dmp && go build -o ../bin/dmp ./cmd/dmp
	@echo "==> All applications built successfully in bin/"

test:
	@echo "==> Testing SSP..."
	cd ssp && go test -v -race ./...
	@echo "==> Testing DSP..."
	cd dsp && go test -v -race ./...
	@echo "==> Testing DMP..."
	cd dmp && go test -v -race ./...
	@echo "==> Testing Identity..."
	cd identity && go test -v -race ./...
	@echo "==> Testing Console..."
	cd console && go test -v -race ./...
	@echo "==> All tests passed!"

# Discover targets only for lint requests so unrelated tasks do not require Go.
ifneq ($(filter lint lint-%,$(MAKECMDGOALS)),)
LINT_MODULES := $(patsubst $(CURDIR)/%,%,$(shell GOWORK="$(CURDIR)/go.work" go list -m -f '{{.Dir}}' || echo discovery-failed))
ifeq ($(strip $(LINT_MODULES)),)
$(error No Go workspace modules found)
endif
ifneq ($(filter discovery-failed,$(LINT_MODULES)),)
$(error Cannot list Go workspace modules)
endif
LINT_TARGETS := $(addprefix lint-,$(LINT_MODULES))
.PHONY: $(LINT_TARGETS)

lint $(LINT_TARGETS):
	@status=0; for dir in $(if $(filter lint,$@),$(LINT_MODULES),$(patsubst lint-%,%,$@)); do \
		echo "==> Linting $$dir..."; \
		(cd "$$dir" && "$(GOLANGCI_LINT)" run --config "$(CURDIR)/.golangci.yml" ./...) || status=$$?; \
	done; exit "$$status"
endif

vulnerability-check:
	@set -e; for service in identity ssp dsp dmp console; do \
		echo "==> Auditing $$service..."; \
		(cd "$$service" && GOWORK=off go mod verify && GOWORK=off "$(GOVULNCHECK)" -test ./...); \
	done

migration-check:
	@docker compose -f deployments/docker-compose.yml config >/dev/null
	@test -s ssp/migrations/000001_init_ssp_schema.up.sql
	@test -s ssp/migrations/000001_init_ssp_schema.down.sql
	@test -s ssp/migrations/000002_ssp_control_plane.up.sql
	@test -s ssp/migrations/000002_ssp_control_plane.down.sql
	@test -s ssp/migrations/000003_ssp_ledger.up.sql
	@test -s ssp/migrations/000003_ssp_ledger.down.sql
	@test -s ssp/migrations/000004_ssp_ledger_audit.up.sql
	@test -s ssp/migrations/000004_ssp_ledger_audit.down.sql
	@test -s ssp/migrations/000005_ssp_click.up.sql
	@test -s ssp/migrations/000005_ssp_click.down.sql
	@test -s ssp/migrations/000006_ssp_outbox_observation.up.sql
	@test -s ssp/migrations/000006_ssp_outbox_observation.down.sql
	@test -s ssp/migrations/000007_ssp_dsp_signing_secret.up.sql
	@test -s ssp/migrations/000007_ssp_dsp_signing_secret.down.sql
	@test -s ssp/migrations/000008_ssp_creative_review.up.sql
	@test -s ssp/migrations/000008_ssp_creative_review.down.sql
	@test -s ssp/migrations/000009_ssp_notice_outbox.up.sql
	@test -s ssp/migrations/000009_ssp_notice_outbox.down.sql
	@test -s ssp/migrations/000010_ssp_dsp_qps_limit.up.sql
	@test -s ssp/migrations/000010_ssp_dsp_qps_limit.down.sql
	@test -s ssp/migrations/000011_ssp_dsp_partner_guard.up.sql
	@test -s ssp/migrations/000011_ssp_dsp_partner_guard.down.sql
	@test -s dsp/migrations/000001_init_dsp_schema.up.sql
	@test -s dsp/migrations/000001_init_dsp_schema.down.sql
	@test -s dsp/migrations/000002_add_dsp_creative_asset_registry.up.sql
	@test -s dsp/migrations/000002_add_dsp_creative_asset_registry.down.sql
	@test -s dsp/migrations/000003_add_dsp_published_config.up.sql
	@test -s dsp/migrations/000003_add_dsp_published_config.down.sql
	@test -s dsp/migrations/000004_dsp_quarantine_resolution.up.sql
	@test -s dsp/migrations/000004_dsp_quarantine_resolution.down.sql
	@test -s dsp/migrations/000005_dsp_spend_ledger_constraints.up.sql
	@test -s dsp/migrations/000005_dsp_spend_ledger_constraints.down.sql
	@test -s dsp/migrations/000006_dsp_spend_audit.up.sql
	@test -s dsp/migrations/000006_dsp_spend_audit.down.sql
	@test -s dsp/migrations/000007_runtime_budget_leases.up.sql
	@test -s dsp/migrations/000007_runtime_budget_leases.down.sql
	@test -s dsp/migrations/000008_dsp_conversion.up.sql
	@test -s dsp/migrations/000008_dsp_conversion.down.sql
	@test -s dsp/migrations/000009_runtime_settlement.up.sql
	@test -s dsp/migrations/000009_runtime_settlement.down.sql
	@test -s dsp/migrations/000013_quarantine_actor.up.sql
	@test -s dsp/migrations/000013_quarantine_actor.down.sql
	@test -s dmp/migrations/000001_init_dmp_schema.up.sql
	@test -s dmp/migrations/000001_init_dmp_schema.down.sql
	@test -s dmp/migrations/000002_dmp_control_plane.up.sql
	@test -s dmp/migrations/000002_dmp_control_plane.down.sql
	@test -s dmp/migrations/000003_dmp_snapshot_import.up.sql
	@test -s dmp/migrations/000003_dmp_snapshot_import.down.sql
	@test -s dmp/migrations/000004_dmp_retention.up.sql
	@test -s dmp/migrations/000004_dmp_retention.down.sql
	@test -s dmp/migrations/000005_dmp_snapshot_purge.up.sql
	@test -s dmp/migrations/000005_dmp_snapshot_purge.down.sql
	@test -s dmp/migrations/000006_dmp_control_audit_phases.up.sql
	@test -s dmp/migrations/000006_dmp_control_audit_phases.down.sql
	@test -s dmp/migrations/000007_dmp_idempotency.up.sql
	@test -s dmp/migrations/000007_dmp_idempotency.down.sql
	@test -s dmp/migrations/000008_dmp_idempotency_retention.up.sql
	@test -s dmp/migrations/000008_dmp_idempotency_retention.down.sql
	@echo "==> Migration files and compose wiring are valid"

run-ssp:
	cd ssp && go run ./cmd/ssp

run-dsp:
	cd dsp && go run ./cmd/dsp

run-dmp:
	cd dmp && go run ./cmd/dmp

infra-up demo: export OPENADS_SNAPSHOT_GID ?= $(shell id -g)
infra-up:
	docker compose -f deployments/docker-compose.yml up -d

infra-down:
	docker compose -f deployments/docker-compose.yml down

retention-drills:
	./dmp/scripts/gate-drills.sh

backup-expiry:
	DMP_BACKUP_DIR="$${DMP_BACKUP_DIR:?set DMP_BACKUP_DIR}" ./dmp/scripts/backup-expiry.sh --apply

clean:
	rm -rf bin ssp/bin dsp/bin dmp/bin

demo:
	docker compose -f deployments/docker-compose.yml up -d
	python3 -B deployments/demo/seed.py
	python3 -B deployments/demo/analytics.py

.PHONY: demo-report
demo-report:
	docker compose -f deployments/docker-compose.yml exec -T mariadb sh -c 'MYSQL_PWD="$$MYSQL_ROOT_PASSWORD" mariadb -uroot --table' < deployments/demo/performance.sql

.PHONY: analytics
analytics:
	python3 -B deployments/demo/analytics.py

.PHONY: coverage coverage-integration
coverage:
	python3 deployments/scripts/core-coverage.py $(COVERAGE_FLAGS)

coverage-integration:
	python3 deployments/scripts/core-coverage.py --integration $(COVERAGE_FLAGS)

SHELL := /bin/bash
GO ?= go
NPM ?= npm
PG_DSN ?= postgres://rcs:rcs@127.0.0.1:5432/rcs?sslmode=disable
BIN := bin

.PHONY: help
help:
	@echo "make deps        启动 PostgreSQL / Redis（docker compose）"
	@echo "make migrate     创建数据库并执行迁移（幂等，无需 psql）"
	@echo "make seed        写入演示种子数据（地图/车辆/任务/告警）"
	@echo "make build       编译全部进程到 bin/"
	@echo "make run-api     启动管理端 BFF (rcs-api)"
	@echo "make run-ext     启动对外协议 (rcs-ext)"
	@echo "make run-sched   启动调度核心 (rcs-sched)"
	@echo "make run-vgw     启动车辆接入 (rcs-vgw)"
	@echo "make run-rt      启动实时推送 (rcs-rt)"
	@echo "make run-worker  启动异步任务 (rcs-worker)"
	@echo "make web-install 安装前端依赖"
	@echo "make web-dev     启动前端开发服务器"
	@echo "make web-build   构建前端"
	@echo "make check       go build + go vet + go test + 契约文档门禁 + 前端构建"

.PHONY: docs-check
docs-check:
	@sum=$$(md5sum docs/algorithm-contracts.md | awk '{print $$1}'); \
	if [ "$$sum" != "93cf6240c5243480233c6d9cf4ecd1ed" ]; then \
		echo "docs/algorithm-contracts.md 必须与共享 v1.5 保持一致（期望 MD5 93cf6240c5243480233c6d9cf4ecd1ed，实际 $$sum）"; \
		exit 1; \
	fi; \
	echo "docs/algorithm-contracts.md MD5 校验通过"

.PHONY: deps
deps:
	docker compose up -d postgres redis

.PHONY: migrate
migrate:
	RCS_PG_DSN="$(PG_DSN)" $(GO) run ./cmd/rcs-migrate

.PHONY: seed
seed:
	RCS_PG_DSN="$(PG_DSN)" $(GO) run ./cmd/rcs-seed

.PHONY: build
build:
	mkdir -p $(BIN)
	$(GO) build -o $(BIN)/rcs-api ./cmd/rcs-api
	$(GO) build -o $(BIN)/rcs-ext ./cmd/rcs-ext
	$(GO) build -o $(BIN)/rcs-sched ./cmd/rcs-sched
	$(GO) build -o $(BIN)/rcs-vgw ./cmd/rcs-vgw
	$(GO) build -o $(BIN)/rcs-rt ./cmd/rcs-rt
	$(GO) build -o $(BIN)/rcs-worker ./cmd/rcs-worker
	$(GO) build -o $(BIN)/rcs-seed ./cmd/rcs-seed
	$(GO) build -o $(BIN)/rcs-migrate ./cmd/rcs-migrate

run-api:
	$(GO) run ./cmd/rcs-api

run-ext:
	$(GO) run ./cmd/rcs-ext

run-sched:
	$(GO) run ./cmd/rcs-sched

run-vgw:
	$(GO) run ./cmd/rcs-vgw

run-rt:
	$(GO) run ./cmd/rcs-rt

run-worker:
	$(GO) run ./cmd/rcs-worker

web-install:
	cd web && $(NPM) install

web-dev:
	cd web && $(NPM) run dev

web-build:
	cd web && $(NPM) run build

check:
	$(GO) build ./...
	$(GO) vet ./...
	$(GO) test ./...
	$(MAKE) docs-check
	cd web && $(NPM) run build

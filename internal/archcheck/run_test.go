package archcheck_test

import (
	"github.com/forgeplex/appkit/internal/assembly"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
)

func TestRun(t *testing.T) {
	t.Run("缺 .appkit.yml 报错提示先创建", func(t *testing.T) {
		dir := writeRepo(t, map[string]string{})
		_, err := archcheck.Run(dir)
		if err == nil || !strings.Contains(err.Error(), "未找到 .appkit.yml") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("domain 仓库四类检查按序汇总", func(t *testing.T) {
		dir := managedRepo(t, map[string]string{
			".appkit.yml": domainYML,
			"go.mod": `module github.com/forgeplex/ledger

go 1.26

require (
	github.com/forgeplex/appkit v0.1.0
	github.com/forgeplex/auth v0.2.0
)
`,
			"internal/ledger/usecase.go": `package ledger

import "github.com/jackc/pgx/v5"
`,
			"internal/rogue/x.go":         "package rogue\n",
			"db/queries/q.sql":            "SELECT * FROM auth.users;\n",
			"db/migrations/0001_init.sql": "CREATE SCHEMA ledger;\n",
			"db/migrations/0002_a.sql":    "ALTER TABLE ledger.x ADD COLUMN c text NOT NULL;\n",
			"db/migrations/0002_b.sql":    "-- b\n",
		})
		got, err := archcheck.Run(dir)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		assertViolations(t, got, []wantV{
			{File: "internal/rogue/x.go", Msg: "受管目录禁止额外 Go 文件"},
			{File: "go.mod", Line: 7, Msg: "github.com/forgeplex/auth"},
			{File: "internal/rogue", Msg: "禁止在 internal/ 下建平级目录 internal/rogue"},
			{File: "internal/ledger/usecase.go", Line: 3, Msg: "pgx"},
			{File: "db/queries/q.sql", Line: 1, Msg: "跨 schema 引用 auth"},
			{File: "db/queries/q.sql", Line: 1, Msg: "禁止 SELECT *"},
			{File: "db/migrations/0002_b.sql", Msg: "重复"},
			{File: "db/migrations/0002_a.sql", Line: 1, Msg: "ADD COLUMN NOT NULL 缺少 DEFAULT"},
		})
	})

	t.Run("system 同样检查依赖、入口和 SQL 归属", func(t *testing.T) {
		dir := managedRepo(t, map[string]string{
			".appkit.yml": "version: 2\nkind: system\nsystem: composite\nmodule: github.com/forgeplex/psp\n",
			"go.mod": `module github.com/forgeplex/psp

go 1.26

require (
	github.com/forgeplex/appkit v0.1.0
	github.com/forgeplex/auth v0.2.0
	github.com/forgeplex/ledger v0.5.0
)
`,
			"cmd/rogue/main.go": `package main

import (
	"github.com/forgeplex/auth"
	"github.com/forgeplex/ledger"
	"github.com/jackc/pgx/v5/pgxpool"
)
`,
			"db/migrations/0001_init.sql": "-- init\n",
			"db/migrations/0001_dup.sql":  "-- dup\n",
		})
		got, err := archcheck.Run(dir)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		// 组合项目禁止手写启动和持有业务 SQL。
		assertViolations(t, got, []wantV{
			{File: "cmd/rogue/main.go", Msg: "禁止第二个 main"},
			{File: "cmd/rogue/main.go", Msg: "受管目录禁止额外 Go 文件"},
			{File: "cmd/rogue/main.go", Line: 6, Msg: "pgxpool"},
			{File: "db/migrations/0001_dup.sql", Msg: "不持有 SQL"},
			{File: "db/migrations/0001_init.sql", Msg: "不持有 SQL"},
			{File: "go.mod", Line: 7, Msg: "禁止 require github.com/forgeplex/auth"},
			{File: "go.mod", Line: 8, Msg: "禁止 require github.com/forgeplex/ledger"},
			{File: "cmd/rogue/main.go", Line: 4, Msg: "禁止 import github.com/forgeplex/auth"},
			{File: "cmd/rogue/main.go", Line: 5, Msg: "禁止 import github.com/forgeplex/ledger"},
			{File: "db/migrations/0001_init.sql", Msg: "重复"},
		})
	})

	t.Run("干净的 domain 仓库零违规", func(t *testing.T) {
		dir := managedRepo(t, map[string]string{
			".appkit.yml": domainYML,
			"go.mod": `module github.com/forgeplex/ledger

go 1.26

require (
	github.com/forgeplex/appkit v0.1.0
	github.com/forgeplex/psp-contracts/go v0.3.0
)
`,
			"internal/ledger/usecase.go": `package ledger

import (
	"context"

	"github.com/forgeplex/appkit/tx"
	"github.com/forgeplex/psp-contracts/go/ledgerv1"
)
`,
			"internal/postgres/read.go": `package postgres

import "github.com/jackc/pgx/v5"
`,
			"db/queries/q.sql":            "SELECT o.id FROM ledger.outbox o;\n",
			"db/migrations/0001_init.sql": "CREATE SCHEMA IF NOT EXISTS ledger;\n",
		})
		got, err := archcheck.Run(dir)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		assertViolations(t, got, nil)
	})

	t.Run("含嵌套 contract/go.mod 的干净 domain 仓库零违规", func(t *testing.T) {
		dir := managedRepo(t, map[string]string{
			".appkit.yml": `version: 2
kind: domain
domain: ledger
module: github.com/forgeplex/ledger
postgres: true
packages: [{path: github.com/forgeplex/ledger/contract/ledgerv1},{path: github.com/forgeplex/subscription/contract/subscriptionv1}]
allowRequires: []
`,
			"go.mod": `module github.com/forgeplex/ledger

go 1.26

require (
	github.com/forgeplex/appkit v0.1.0
	github.com/forgeplex/ledger/contract v0.1.0
	github.com/forgeplex/subscription/contract v0.1.0
)
`,
			"contract/go.mod": `module github.com/forgeplex/ledger/contract

go 1.26

require github.com/forgeplex/appkit v0.1.0
`,
			"contract/ledgerv1/service.go": `package ledgerv1

import "github.com/forgeplex/appkit/apperr"
`,
			"internal/ledger/usecase.go": `package ledger

import (
	"context"

	"github.com/forgeplex/appkit/tx"
	"github.com/forgeplex/ledger/contract/ledgerv1"
	"github.com/forgeplex/subscription/contract/subscriptionv1"
)
`,
			"internal/postgres/read.go": `package postgres

import "github.com/jackc/pgx/v5"
`,
			"db/queries/q.sql":            "SELECT o.id FROM ledger.outbox o;\n",
			"db/migrations/0001_init.sql": "CREATE SCHEMA IF NOT EXISTS ledger;\n",
		})
		got, err := archcheck.Run(dir)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		assertViolations(t, got, nil)
	})
}

func managedRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if strings.Contains(files[".appkit.yml"], "kind: domain") {
		if _, ok := files["contract/go.mod"]; !ok {
			files["contract/go.mod"] = "module github.com/forgeplex/ledger/contract\n"
		}
		files["contract/contract.yaml"] = "version: 1\noperations: []\n"
	}
	dir := writeRepo(t, files)
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	return dir
}

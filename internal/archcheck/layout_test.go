package archcheck_test

import (
	"github.com/forgeplex/appkit/internal/manifest"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
)

func TestCheckLayout(t *testing.T) {
	cfg := &archcheck.Config{
		Version: 1,
		Kind:    archcheck.KindDomain,
		Domain:  "ledger",
		Module:  "github.com/forgeplex/ledger",
	}

	tests := []struct {
		name  string
		cfg   *archcheck.Config
		files map[string]string
		want  []wantV
	}{
		{
			name: "标准组件目录与按功能嵌套子包零违规",
			cfg:  cfg,
			files: map[string]string{
				"internal/ledger/service.go":         "package ledger\n",
				"internal/ledger/journal/entry.go":   "package journal\n",
				"internal/ledger/settlement/calc.go": "package settlement\n",
				"internal/postgres/store.go":         "package postgres\n",
				"internal/http/handler.go":           "package http\n",
				"internal/inbox/consumer.go":         "package inbox\n",
				"internal/module/module.go":          "package module\n",
			},
		},
		{
			name: "禁止在 internal 下建平级业务目录",
			cfg:  cfg,
			files: map[string]string{
				"internal/ledger/service.go": "package ledger\n",
				"internal/report/report.go":  "package report\n",
				"internal/util/helper.go":    "package util\n",
			},
			want: []wantV{
				{File: "internal/report", Msg: "禁止在 internal/ 下建平级目录 internal/report"},
				{File: "internal/util", Msg: "禁止在 internal/ 下建平级目录 internal/util"},
			},
		},
		{
			name: "禁止在业务包下按层拆子包",
			cfg:  cfg,
			files: map[string]string{
				"internal/ledger/model/user.go":       "package model\n",
				"internal/ledger/service/posting.go":  "package service\n",
				"internal/ledger/repo/account.go":     "package repo\n",
				"internal/ledger/dto/response.go":     "package dto\n",
				"internal/ledger/journal/models/x.go": "package models\n",
			},
			want: []wantV{
				{File: "internal/ledger/dto", Msg: "禁止按层拆子包"},
				{File: "internal/ledger/journal/models", Msg: "禁止按层拆子包"},
				{File: "internal/ledger/model", Msg: "禁止按层拆子包"},
				{File: "internal/ledger/repo", Msg: "禁止按层拆子包"},
				{File: "internal/ledger/service", Msg: "禁止按层拆子包"},
			},
		},
		{
			name: "旧版配置 system 仓库允许自定义 internal 但禁止 sqlc.yaml 与 db/queries",
			cfg:  &archcheck.Config{Version: 1, Kind: archcheck.KindSystem, Module: "github.com/forgeplex/psp"},
			files: map[string]string{
				"internal/anything/x.go": "package anything\n",
				"sqlc.yaml":              "version: \"2\"\n",
				"db/queries/q.sql":       "SELECT 1;\n",
			},
			want: []wantV{
				{File: "sqlc.yaml", Msg: "禁止包含 sqlc.yaml"},
				{File: "db/queries", Msg: "禁止包含 db/queries/"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeRepo(t, tt.files)
			got, err := archcheck.CheckLayout(dir, tt.cfg)
			if err != nil {
				t.Fatalf("CheckLayout: %v", err)
			}
			assertViolations(t, got, tt.want)
		})
	}
}

func TestSystemPackageOwnership(t *testing.T) {
	cfg := &archcheck.Config{Kind: archcheck.KindSystem, Project: &manifest.Project{
		System:   "shop",
		Adapters: manifest.Adapters{Composition: []string{"internal/app", "internal/Common/app", "internal/shop/privileged"}, Transport: []string{"internal/web"}},
	}}
	dir := writeRepo(t, map[string]string{
		"internal/shop/order/create.go":   "package order",
		"internal/shop/privileged/run.go": "package privileged",
		"internal/app/main.go":            "package app",
		"internal/web/routes.go":          "package web",
		"internal/web/child/routes.go":    "package child",
		"internal/Common/app/main.go":     "package app",
		"internal/extra.go":               "package extra",
		"internal/custom/x.go":            "package custom",
	})
	got, err := archcheck.CheckLayout(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	assertViolations(t, got, []wantV{
		{File: "internal/Common/app/main.go", Msg: "精确匹配"},
		{File: "internal/custom/x.go", Msg: "精确匹配"},
		{File: "internal/extra.go", Msg: "精确匹配"},
		{File: "internal/shop/privileged/run.go", Msg: "精确匹配"},
		{File: "internal/web/child/routes.go", Msg: "精确匹配"},
	})
}

func TestSystemBusinessImports(t *testing.T) {
	const mod = "example.com/shop"
	cfg := &archcheck.Config{Kind: archcheck.KindSystem, Module: mod, Project: &manifest.Project{
		Module: mod, System: "shop", Kind: "system",
		Adapters: manifest.Adapters{Transport: []string{"internal/web"}},
	}}
	dir := writeRepo(t, map[string]string{"internal/shop/order/create.go": `package order
import (
"context"
"net/http"
"example.com/shop/internal/web"
)`})
	vs, err := archcheck.CheckImports(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	assertViolations(t, vs, []wantV{{File: "internal/shop/order/create.go", Msg: "业务包零 infra"}, {File: "internal/shop/order/create.go", Msg: "组合业务禁止"}})
}

func TestSystemRemoteProviderTests(t *testing.T) {
	cfg := &archcheck.Config{Kind: archcheck.KindSystem, Project: &manifest.Project{
		System: "shop", Packages: []manifest.Package{{Remotes: []manifest.Remote{{}}}},
	}}
	dir := writeRepo(t, map[string]string{
		"internal/remote/provider.go":            "package remote",
		"internal/remote/provider_test.go":       "package remote_test",
		"internal/remote/other.go":               "package remote",
		"internal/remote/child/provider_test.go": "package child",
	})
	got, err := archcheck.CheckLayout(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	assertViolations(t, got, []wantV{
		{File: "internal/remote/child/provider_test.go", Msg: "精确匹配"},
		{File: "internal/remote/other.go", Msg: "精确匹配"},
	})
	cfg.Project.Packages = nil
	if got, err := archcheck.CheckLayout(dir, cfg); err != nil || len(got) != 4 {
		t.Fatalf("undeclared remote: %v %v", got, err)
	}
}

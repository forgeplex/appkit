package archcheck

import "slices"

// Rule describes one check family. Its mechanism describes what is enforced
// locally. A local result cannot attest to a protected review on the host.
type Rule struct {
	ID        string `json:"id"`
	ADR       string `json:"adr"`
	Title     string `json:"title"`
	Mechanism string `json:"mechanism"`
	Location  string `json:"location"`
	Fix       string `json:"fix"`
	Example   string `json:"example"`
}

const (
	Declaration = "AK001"
	Assembly    = "AK002"
	Requires    = "AK003"
	Layout      = "AK004"
	Imports     = "AK005"
	SQL         = "AK006"
	Queries     = "AK007"
	Sources     = "AK008"
	Migrations  = "AK009"
	DDL         = "AK010"
	ConfigFiles = "AK011"
	RouteDocs   = "AK012"
	RuleDrift   = "AK013"
	SQLC        = "AK014"
	UseCases    = "AK015"
)
const singlePath = "docs/adr/0194-single-development-path.md"

var rules = []Rule{
	{UseCases, "docs/adr/0248-baseline.md", "用例文件与测试", "静态检查", "internal/<domain>", "每个普通操作使用独立实现及测试文件", "usecase_getitem.go 和 usecase_getitem_test.go"},
	{Declaration, singlePath, "项目声明", "解析", ".appkit.yml", "核对版本、角色与 go.mod", "version: 2"},
	{Assembly, singlePath, "受管装配", "生成与静态检查", "internal/module", "修改声明并重新生成", "appkit gen app"},
	{Requires, singlePath, "模块边界", "静态检查", "go.mod", "依赖契约模块", "example.org/catalog/contract"},
	{Layout, singlePath, "目录与分层", "静态检查", "internal/<domain>", "领域按业务能力组织，组合宿主移除自有 SQL 和存储", "internal/catalog/item"},
	{Imports, singlePath, "导入边界", "静态检查", "internal/postgres", "将驱动访问下移到存储适配器", "internal/postgres/store.go"},
	{SQL, singlePath, "数据库所有权", "静态检查", "db", "仅访问自有 schema", "SELECT id FROM catalog.items"},
	{Queries, singlePath, "查询规则", "静态检查", "db/queries", "修正查询源文件后重新生成", "appkit gen sqlc"},
	{Sources, singlePath, "领域源码", "静态检查", "internal/<domain>", "补充真实用例及边界测试", "internal/catalog/item_test.go"},
	{Migrations, singlePath, "迁移顺序", "静态检查", "db/migrations", "使用连续的迁移编号", "0001_catalog.sql"},
	{DDL, singlePath, "迁移与表结构", "静态检查", "db/migrations", "核对表所有权与租户策略", "db/migrations/0001_catalog.sql"},
	{ConfigFiles, singlePath, "配置文件", "静态检查", "配置目录", "按声明修正配置项", "appkit check"},
	{RouteDocs, singlePath, "路由文档", "静态检查", "api", "从操作声明重新生成文档", "appkit gen app"},
	{RuleDrift, singlePath, "规则漂移", "生成物比对", "仓库根目录", "同步受管规则并检查差异", "appkit sync"},
	{SQLC, singlePath, "sqlc 生成物", "生成物比对", "internal/postgres/sqlc", "从 SQL 源重新生成", "appkit gen sqlc"},
}

func Rules() []Rule { return slices.Clone(rules) }
func Lookup(id string) (Rule, bool) {
	for _, rule := range rules {
		if rule.ID == id {
			return rule, true
		}
	}
	return Rule{}, false
}

// CheckError preserves the failed stage when a check could not run.
type CheckError struct {
	ID  string
	Err error
}

func (e *CheckError) Error() string { return e.Err.Error() }
func (e *CheckError) Unwrap() error { return e.Err }

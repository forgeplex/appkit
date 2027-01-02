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
	Evidence  string `json:"evidence"`
	Limit     string `json:"limit"`
}

const (
	Declaration         = "AK001"
	Assembly            = "AK002"
	Requires            = "AK003"
	Layout              = "AK004"
	Imports             = "AK005"
	SQL                 = "AK006"
	Queries             = "AK007"
	Sources             = "AK008"
	Migrations          = "AK009"
	DDL                 = "AK010"
	ConfigFiles         = "AK011"
	RouteDocs           = "AK012"
	RuleDrift           = "AK013"
	SQLC                = "AK014"
	UseCases            = "AK015"
	ContractCompile     = "AK016"
	AtomicWriter        = "AK017"
	Gateway             = "AK018"
	IndependentApproval = "AK019"
	SharedTables        = "AK020"
	ErrorCodes          = "AK021"
	ModuleBoundary      = "AK022"
	HostIdentity        = "AK023"
	ContractSurface     = "AK024"
)
const singlePath = "docs/adr/0194-single-development-path.md"

var rules = []Rule{
	{Declaration, singlePath, "项目声明", "解析", ".appkit.yml", "核对版本、角色与 go.mod", "version: 2", "internal/archcheck/archcheck_test.go#TestLoadConfig", "未执行应用构造"},
	{Assembly, singlePath, "受管装配", "生成与静态检查", "internal/module", "修改声明并重新生成", "appkit gen app", "internal/assembly/generate_test.go#TestEditCycle", "未验证业务授权"},
	{Requires, singlePath, "模块边界", "静态检查", "go.mod", "依赖契约模块", "example.org/catalog/contract", "internal/archcheck/requires_test.go#TestCheckRequires", "依赖图仍须独立构建"},
	{Layout, singlePath, "目录与分层", "静态检查", "internal/<domain>", "领域按业务能力组织，组合宿主移除自有 SQL 和存储", "internal/catalog/item", "internal/archcheck/layout_test.go#TestCheckLayout", "目录合规不能证明数据所有权"},
	{Imports, singlePath, "导入边界", "静态检查", "internal/postgres", "将驱动访问下移到存储适配器", "internal/postgres/store.go", "internal/archcheck/project_test.go#TestTechnicalDependencyOwnership", "生产源码静态扫描，无法判断外部批准"},
	{SQL, singlePath, "数据库所有权", "静态检查", "db", "仅访问自有 schema", "SELECT id FROM catalog.items", "internal/archcheck/sqlcheck_test.go#TestCheckSQL", "动态SQL仍需数据库角色约束"},
	{Queries, singlePath, "查询规则", "静态检查", "db/queries", "修正查询源文件后重新生成", "appkit gen sqlc", "internal/archcheck/querycheck_test.go#TestCheckQueries", "不代替查询计划和性能复测"},
	{Sources, singlePath, "领域源码", "静态检查", "internal/<domain>", "补充真实用例及边界测试", "internal/catalog/item_test.go", "internal/archcheck/domain_sources_test.go#TestDomainSourceRules", "测试存在性不证明覆盖全部用例"},
	{Migrations, singlePath, "迁移顺序", "静态检查", "db/migrations", "使用连续的迁移编号", "0001_catalog.sql", "internal/archcheck/migrations_test.go#TestCheckMigrations", "顺序检查不执行迁移"},
	{DDL, singlePath, "迁移与表结构", "静态检查", "db/migrations", "核对表所有权与租户策略", "db/migrations/0001_catalog.sql", "internal/archcheck/ddlcheck_test.go#TestCheckMigrationDDL", "仍需临时库验证权限和回滚"},
	{ConfigFiles, singlePath, "配置文件", "静态检查", "配置目录", "按声明修正配置项", "appkit check", "internal/archcheck/configcheck_test.go#TestCheckConfigs", "不检查部署后的实际配置"},
	{RouteDocs, singlePath, "路由文档", "静态检查", "api", "从操作声明重新生成文档", "appkit gen app", "internal/archcheck/routedoc_test.go#TestCheckRouteDocs", "不证明线上路由可达"},
	{RuleDrift, singlePath, "规则漂移", "生成物比对", "仓库根目录", "同步受管规则并检查差异", "appkit sync", "ruleset/sync_test.go#TestCheck_漂移检测", "不证明独立合并保护"},
	{SQLC, singlePath, "sqlc 生成物", "生成物比对", "internal/postgres/sqlc", "从 SQL 源重新生成", "appkit gen sqlc", "internal/scaffold/sqlc_test.go#TestManagedSQLCChangesOnlyUnmodifiedOutputs", "不验证实际查询结果"},
	{UseCases, "docs/adr/0248-baseline.md", "用例文件与测试", "静态检查", "internal/<domain>", "每个普通操作使用独立实现及测试文件", "usecase_getitem.go 和 usecase_getitem_test.go", "internal/archcheck/usecase_test.go#TestUseCaseOwnership", "断言存在性不证明业务语义"},
	{ContractCompile, singlePath, "契约接收方类型", "编译与验收测试", "internal/module", "将生成入口绑定到指定 Service", "appkit gen app", "internal/acceptance/managed_test.go#TestManagedDomainAndSystem", "需要执行消费者构建"},
	{AtomicWriter, singlePath, "事务内写入", "运行时守卫与数据库测试", "internal/postgres", "仅向当前写执行器传事务回调上下文", "sqlc.New(w.db)", "pgtx/writer_test.go#TestAtomicWriterDatabaseFacts", "数据库角色与实际效果需单独复验"},
	{Gateway, "docs/adr/0248-baseline.md", "已认证的服务入口", "运行时守卫与集成测试", "组合宿主", "验签后仍须通过内部服务路由", "examples/catalog", "internal/acceptance/catalog_test.go#TestCatalogExample", "夹具使用临时密钥，未验证部署"},
	{IndependentApproval, singlePath, "独立边界批准", "受信检查与人工审批", "受保护的合并入口", "固定工具、基线和差异，由独立维护方批准", "docs/reference/SECURITY.md", "internal/boundary/boundary_test.go#TestCandidateCannotApproveItself", "仅有本地反例，平台试点待验 #199"},
	{SharedTables, singlePath, "非租户域共享表声明", "静态提示", ".appkit.yml", "仅需角色校验时移除 sharedTables 并声明 db/access.yaml", "sharedTables: [items]", "internal/cli/rules_test.go#TestCheckSharedTablesAdvice", "不验证实际数据库的 RLS 策略"},
	{ErrorCodes, singlePath, "业务错误码", "静态检查，默认提示，可显式阻断", "internal/<domain>", "核对本域 errors 声明与 apperr.New 的码和 HTTP 状态，按需使用生成常量", "appkit check -json", "internal/archcheck/error_codes_test.go#TestErrorCodes", "仅核对直接构造的常量错误，缺少目录或无法静态求值时标记未核验"},
	{ModuleBoundary, singlePath, "跨模块角色与归属", "显式启用的离线静态检查", "go.mod、contract/go.mod、Go 导入及独立角色清单", "核对选中版本的角色与归属，移除反向依赖", "appkit check -module-roles roles.yml", "internal/archcheck/roles_test.go#TestModuleRoles", "依赖独立维护的清单与离线缓存，不证明真实部署或审批"},
	{HostIdentity, singlePath, "共享域判断具体宿主身份", "显式启用的 Go 静态检查", "共享域手写代码与独立角色清单的 system.subjects", "用业务能力或受信范围表达约束，保留租户和对象授权", "appkit check -module-roles roles.yml", "internal/archcheck/host_identity_test.go#TestHostIdentity", "仅匹配已登记的主体和可静态识别的 AppKit 身份字段比较，不证明运行时授权"},
	{ContractSurface, singlePath, "领域公开入口", "受管清单与 Go 静态语法检查", "领域根包和组合仓模块引用", "仅通过生成入口装配，业务接口迁至 contract", "appkit check", "internal/archcheck/surface_test.go#TestContractSurface", "检查生产源码的声明与直接引用，不追踪动态调用"},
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

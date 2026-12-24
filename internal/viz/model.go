package viz

import (
	"time"

	"github.com/forgeplex/appkit/internal/assembly"
)

// WorkspaceSnapshot is the complete read-only static analysis of an AppKit workspace.
type WorkspaceSnapshot struct {
	RootPath        string             `json:"rootPath"`
	ScannedAt       time.Time          `json:"scannedAt"`
	ScanDurationMs  int64              `json:"scanDurationMs"`
	AppKitCLIVer    string             `json:"appkitCliVersion"`
	Groups          []GroupMeta        `json:"groups"`
	Repos           []RepoInfo         `json:"repos"`
	Subsystems      []SubsystemInfo    `json:"subsystems"`
	ExternalDomains []ExternalDomain   `json:"externalDomains"`
	Contracts       []ContractSpec     `json:"contracts"`
	SharedEvents    []EventTopicSpec   `json:"sharedEvents"`
	Targets         []TargetRoleSpec   `json:"targets"`
	Edges           []TopologyEdge     `json:"edges"`
	RLSAudit        []RLSAuditIssue    `json:"rlsAudit"`
	PermAudit       PermissionAudit    `json:"permAudit"`
	AuthAudit       AuthSchemeAudit    `json:"authAudit"`
	RouteDocLint    RouteDocLintReport `json:"routeDocLint"`
	UnifiedLint     UnifiedLintReport  `json:"unifiedLint"`
	Summary         WorkspaceSummary   `json:"summary"`
}

type GroupMeta struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Accent      string `json:"accent"`
	Order       int    `json:"order"`
}

type WorkspaceSummary struct {
	SystemCount         int `json:"systemCount"`
	SubsystemCount      int `json:"subsystemCount"`
	DomainCount         int `json:"domainCount"`
	ExternalDomainCount int `json:"externalDomainCount"`
	ContractCount       int `json:"contractCount"`
	MethodCount         int `json:"methodCount"`
	RouteCount          int `json:"routeCount"`
	SurfaceCount        int `json:"surfaceCount,omitempty"`
	PermissionCount     int `json:"permissionCount"`
	TableCount          int `json:"tableCount"`
	RLSTableCount       int `json:"rlsTableCount"`
	TenantTableCount    int `json:"tenantTableCount"`
	RLSGapCount         int `json:"rlsGapCount"`
	EventTopicCount     int `json:"eventTopicCount"`
	TargetCount         int `json:"targetCount"`
}

type RepoInfo struct {
	ModulePermissions []PermissionInfo   `json:"modulePermissions,omitempty"`
	Declarations      *DeclarationReport `json:"declarations,omitempty"`

	Lifecycles       []LifecycleInfo  `json:"lifecycles,omitempty"`
	Name             string           `json:"name"`
	RelPath          string           `json:"relPath"`
	AbsPath          string           `json:"absPath"`
	Kind             string           `json:"kind"`     // "system" | "domain"
	Category         string           `json:"category"` // structural role in the workspace
	Domain           string           `json:"domain"`
	Module           string           `json:"module"`
	ContractsRef     string           `json:"contractsRef"`
	AllowRequires    []string         `json:"allowRequires"`
	GoVersion        string           `json:"goVersion"`
	AppKitVersion    string           `json:"appkitVersion"`
	ForgeplexDeps    []ModuleDep      `json:"forgeplexDeps"`
	Provides         []BindingInfo    `json:"provides"`
	Consumes         []BindingInfo    `json:"consumes"`
	Routes           []RouteInfo      `json:"routes"`
	RouteGroups      []RouteGroup     `json:"routeGroups"`
	Surfaces         []SurfaceInfo    `json:"surfaces,omitempty"`
	Permissions      []PermissionInfo `json:"permissions"`
	AuthSchemes      []AuthSchemeInfo `json:"authSchemes,omitempty"`
	AuthPolicies     []AuthPolicyInfo `json:"authPolicies,omitempty"`
	ErrorCodes       []string         `json:"errorCodes,omitempty"`
	Workers          []string         `json:"workers,omitempty"`
	SubscribedTopics []string         `json:"subscribedTopics"`
	PublishedTopics  []string         `json:"publishedTopics"`
	HealthChecks     []string         `json:"healthChecks"`
	Features         RepoFeatures     `json:"features"`
	Layers           []LayerInfo      `json:"layers"`
	QueryFiles       []string         `json:"queryFiles,omitempty"`
	Migrations       []MigrationFile  `json:"migrations"`
	Tables           []TableInfo      `json:"tables"`
	CmdBinaries      []string         `json:"cmdBinaries,omitempty"`
	TotalGoFiles     int              `json:"totalGoFiles"`
	TotalGoLines     int              `json:"totalGoLines"`
}

// SubsystemInfo breaks open a composition root into its fine-grained internal modules.
type SubsystemInfo struct {
	ID           string   `json:"id"`
	Repo         string   `json:"repo"`
	Name         string   `json:"name"`
	Role         string   `json:"role"`     // "gateway" | "bff" | "orchestrator" | "wiring" | "infra"
	Category     string   `json:"category"` // swimlane id
	RelPath      string   `json:"relPath"`
	GoFiles      int      `json:"goFiles"`
	TestFiles    int      `json:"testFiles"`
	Lines        int      `json:"lines"`
	ContractDeps []string `json:"contractDeps,omitempty"`
	RouteCount   int      `json:"routeCount"`
	KeyTypes     []string `json:"keyTypes,omitempty"`
}

type LayerInfo struct {
	Name        string   `json:"name"` // "http" | "inbox" | "module" | "domain" | "postgres"
	Path        string   `json:"path"`
	GoFiles     int      `json:"goFiles"`
	TestFiles   int      `json:"testFiles"`
	Lines       int      `json:"lines"`
	MaxFile     string   `json:"maxFile,omitempty"`
	MaxFileLine int      `json:"maxFileLines,omitempty"`
	KeySymbols  []string `json:"keySymbols,omitempty"`
}

type RouteGroup struct {
	Prefix string      `json:"prefix"`
	Count  int         `json:"count"`
	Routes []RouteInfo `json:"routes"`
}

type RepoFeatures struct {
	HasOutboxPublisher bool `json:"hasOutboxPublisher"`
	HasOutboxRelay     bool `json:"hasOutboxRelay"`
	HasVerifyTenantRLS bool `json:"hasVerifyTenantRls"`
	HasMigrations      bool `json:"hasMigrations"`
	HasWorker          bool `json:"hasWorker"`
}

type ModuleDep struct {
	Module  string `json:"module"`
	Version string `json:"version"`
	Kind    string `json:"kind"` // "appkit" | "domain-local" | "domain-external" | "contract" | "bus" | "other"
}

type BindingInfo struct {
	Kind     string `json:"kind"`
	Type     string `json:"type"`
	Name     string `json:"name,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

type SurfaceInfo struct {
	Name       string `json:"name"`
	Addr       string `json:"addr,omitempty"`
	RouteCount int    `json:"routeCount"`
	File       string `json:"file,omitempty"`
	Line       int    `json:"line,omitempty"`
}

type RouteInfo struct {
	Applications []string `json:"applications,omitempty"`
	Expose       string   `json:"expose,omitempty"`
	Input        string   `json:"input,omitempty"`
	Output       string   `json:"output,omitempty"`
	Adapter      string   `json:"adapter,omitempty"`
	Service      string   `json:"service,omitempty"`
	declaredDoc  string

	declaredBinding *assembly.AdapterBinding

	ID            string          `json:"id"`
	Repo          string          `json:"repo"`
	Domain        string          `json:"domain"`
	Category      string          `json:"category"`
	Surface       string          `json:"surface,omitempty"`
	Group         string          `json:"group"`
	Method        string          `json:"method"`
	Pattern       string          `json:"pattern"`
	Handler       string          `json:"handler,omitempty"`
	Security      string          `json:"security"` // "public" | "permission" | "api-auth" | "internal-service" | "auth" | "mount"
	Permission    string          `json:"permission,omitempty"`
	PermRaw       string          `json:"permRaw,omitempty"`
	AuthScheme    string          `json:"authScheme,omitempty"`
	AuthPolicy    string          `json:"authPolicy,omitempty"`
	AuthSchemeRaw string          `json:"authSchemeRaw,omitempty"`
	AuthPolicyRaw string          `json:"authPolicyRaw,omitempty"`
	File          string          `json:"file"`
	Line          int             `json:"line"`
	Summary       string          `json:"summary,omitempty"`
	Description   string          `json:"description,omitempty"`
	Tag           string          `json:"tag,omitempty"`
	Deprecated    string          `json:"deprecated,omitempty"`
	DocStatus     string          `json:"docStatus,omitempty"` // "ok" | "missing" | "invalid" | "exempt"
	DocStub       string          `json:"docStub,omitempty"`
	DocIssues     []RouteDocIssue `json:"docIssues,omitempty"`
	Spec          *RouteSpec      `json:"spec,omitempty"`
}

type RouteDocIssue struct {
	Severity string `json:"severity"` // "error" | "advisory"
	Rule     string `json:"rule"`     // "route-doc-missing" | "route-doc-summary-empty" | "route-doc-unknown-directive" | "route-doc-untyped-response"
	File     string `json:"file"`
	Line     int    `json:"line"`
	Route    string `json:"route"`
	Repo     string `json:"repo"`
	Message  string `json:"message"`
}

type RouteDocLintReport struct {
	Status           string               `json:"status"`
	UnresolvedSites  int                  `json:"unresolvedSites,omitempty"`
	TotalRoutes      int                  `json:"totalRoutes"`
	DocumentedRoutes int                  `json:"documentedRoutes"`
	ExemptRoutes     int                  `json:"exemptRoutes"`
	MissingRoutes    int                  `json:"missingRoutes"`
	InvalidRoutes    int                  `json:"invalidRoutes"`
	CoveragePct      int                  `json:"coveragePct"`
	ByRepo           []RepoDocLintSummary `json:"byRepo"`
	Issues           []RouteDocIssue      `json:"issues"`
}

type RepoDocLintSummary struct {
	UnresolvedSites int    `json:"unresolvedSites,omitempty"`
	Repo            string `json:"repo"`
	Domain          string `json:"domain"`
	Total           int    `json:"total"`
	Documented      int    `json:"documented"`
	Exempt          int    `json:"exempt"`
	Missing         int    `json:"missing"`
	Errors          int    `json:"errors"`
	Advisories      int    `json:"advisories"`
}

type RouteResponse struct {
	Array   bool              `json:"array,omitempty"`
	Status  int               `json:"status"`
	Kind    string            `json:"kind"`
	Media   string            `json:"media,omitempty"`
	Type    string            `json:"type,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Open    bool              `json:"open,omitempty"`
	Fields  []RouteField      `json:"fields,omitempty"`
}
type RouteSpec struct {
	Responses      []RouteResponse `json:"responses,omitempty"`
	PathParams     []RouteField    `json:"pathParams,omitempty"`
	QueryParams    []RouteField    `json:"queryParams,omitempty"`
	RequestType    string          `json:"requestType,omitempty"`
	RequestOptBody bool            `json:"requestOptionalBody,omitempty"`
	RequestBody    []RouteField    `json:"requestBody,omitempty"`
	ResponseStatus int             `json:"responseStatus,omitempty"`
	ResponseType   string          `json:"responseType,omitempty"`
	ResponseBody   []RouteField    `json:"responseBody,omitempty"`
	ContractPkg    string          `json:"contractPkg,omitempty"`
	Notes          []string        `json:"notes,omitempty"`
}

type RouteField struct {
	Name       string       `json:"name"`
	Type       string       `json:"type"`
	Required   bool         `json:"required"`
	Optional   bool         `json:"optional"`
	Nullable   bool         `json:"nullable,omitempty"`
	EnumValues []string     `json:"enumValues,omitempty"`
	Doc        string       `json:"doc,omitempty"`
	Children   []RouteField `json:"children,omitempty"`
}

type PermissionInfo struct {
	Repo        string `json:"repo"`
	Domain      string `json:"domain"`
	Category    string `json:"category,omitempty"`
	Code        string `json:"code"`
	ConstName   string `json:"constName,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	BoundRoutes int    `json:"boundRoutes"`
}

type PermissionAudit struct {
	TotalDeclared   int      `json:"totalDeclared"`
	TotalBound      int      `json:"totalBound"`
	UnusedDeclared  []string `json:"unusedDeclared,omitempty"`
	UndeclaredBound []string `json:"undeclaredBound,omitempty"`
}

type AuthSchemeInfo struct {
	Repo        string `json:"repo"`
	Domain      string `json:"domain"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	Mechanism   string `json:"mechanism,omitempty"`
	Description string `json:"description,omitempty"`
	BoundRoutes int    `json:"boundRoutes"`
}

type AuthPolicyInfo struct {
	Repo        string   `json:"repo"`
	Domain      string   `json:"domain"`
	Scheme      string   `json:"scheme"`
	Code        string   `json:"code"`
	Name        string   `json:"name,omitempty"`
	Category    string   `json:"category,omitempty"`
	Description string   `json:"description,omitempty"`
	Scopes      []string `json:"scopes,omitempty"`
	Flags       []string `json:"flags,omitempty"`
	BoundRoutes int      `json:"boundRoutes"`
}

type AuthSchemeAudit struct {
	TotalSchemes       int      `json:"totalSchemes"`
	TotalPolicies      int      `json:"totalPolicies"`
	TotalBoundRoutes   int      `json:"totalBoundRoutes"`
	UndeclaredSchemes  []string `json:"undeclaredSchemes,omitempty"`
	UndeclaredPolicies []string `json:"undeclaredPolicies,omitempty"`
	UnusedPolicies     []string `json:"unusedPolicies,omitempty"`
}

type RLSAuditIssue struct {
	Schema    string `json:"schema,omitempty"`
	Repo      string `json:"repo"`
	Domain    string `json:"domain"`
	Table     string `json:"table"`
	File      string `json:"file,omitempty"`
	EnableRLS bool   `json:"enableRls"`
	ForceRLS  bool   `json:"forceRls"`
	Severity  string `json:"severity"` // "error" | "warn"
}

type UnifiedLintIssue struct {
	Severity string `json:"severity"` // "error" | "warning" | "advisory" | "info"
	Category string `json:"category"` // "permission" | "rls" | "route-doc"
	Rule     string `json:"rule"`
	Repo     string `json:"repo"`
	Domain   string `json:"domain,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Target   string `json:"target"`
	Message  string `json:"message"`
	Fix      string `json:"fix,omitempty"`
	External bool   `json:"external,omitempty"`
}

type UnifiedLintSummary struct {
	Total      int            `json:"total"`
	Errors     int            `json:"errors"`
	Warnings   int            `json:"warnings"`
	Advisories int            `json:"advisories"`
	Infos      int            `json:"infos"`
	ByCategory map[string]int `json:"byCategory"`
	ByRule     map[string]int `json:"byRule"`
}

type DeclarationReport struct {
	UnresolvedSites int                       `json:"unresolvedSites,omitempty"`
	MountCandidates []assembly.MountCandidate `json:"mountCandidates,omitempty"`
	Adapters        []assembly.AdapterBinding `json:"adapters,omitempty"`
	Repo            string                    `json:"repo"`
	Counts          *assembly.Inventory       `json:"counts,omitempty"`
	Error           string                    `json:"error,omitempty"`
}

type UnifiedLintReport struct {
	Declarations []DeclarationReport `json:"declarations,omitempty"`

	WorkspaceRoot string             `json:"workspaceRoot"`
	Scope         string             `json:"scope"`
	ChangedFiles  int                `json:"changedFiles,omitempty"`
	Summary       UnifiedLintSummary `json:"summary"`
	Issues        []UnifiedLintIssue `json:"issues"`
}

type ExternalDomain struct {
	Name         string           `json:"name"`
	Category     string           `json:"category"`
	Module       string           `json:"module"`
	Version      string           `json:"version"`
	HasContract  bool             `json:"hasContract"`
	SchemaSource string           `json:"schemaSource,omitempty"`
	Migrations   []MigrationFile  `json:"migrations,omitempty"`
	QueryFiles   []string         `json:"queryFiles,omitempty"`
	Tables       []TableInfo      `json:"tables,omitempty"`
	Permissions  []PermissionInfo `json:"permissions,omitempty"`
}

type ContractSpec struct {
	ID        string           `json:"id"`
	Package   string           `json:"package"`
	System    string           `json:"system"`
	Category  string           `json:"category"`
	RelPath   string           `json:"relPath"`
	Provider  string           `json:"provider,omitempty"`
	Consumers []string         `json:"consumers,omitempty"`
	Types     []ContractType   `json:"types"`
	Methods   []ContractMethod `json:"methods"`
}

type ContractType struct {
	Name   string          `json:"name"`
	Doc    string          `json:"doc,omitempty"`
	Fields []ContractField `json:"fields"`
}

type ContractMethod struct {
	Name       string          `json:"name"`
	Path       string          `json:"path"`
	Doc        string          `json:"doc,omitempty"`
	Idempotent bool            `json:"idempotent"`
	Request    []ContractField `json:"request"`
	Response   []ContractField `json:"response"`
}

type ContractField struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required,omitempty"`
}

type EventTopicSpec struct {
	Topic       string   `json:"topic"`
	Category    string   `json:"category"`
	ConstName   string   `json:"constName,omitempty"`
	SourceFile  string   `json:"sourceFile,omitempty"`
	Publishers  []string `json:"publishers,omitempty"`
	Subscribers []string `json:"subscribers,omitempty"`
}

type TargetRoleSpec struct {
	Name    string   `json:"name"`
	Modules []string `json:"modules"`
}

type TopologyEdge struct {
	ID       string   `json:"id"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Kind     string   `json:"kind"` // "compose" | "contract" | "event"
	Label    string   `json:"label"`
	Details  []string `json:"details,omitempty"`
	Optional bool     `json:"optional,omitempty"`
}

type MigrationFile struct {
	Name string `json:"name"`
	Seq  string `json:"seq"`
	Size int64  `json:"size"`
}

type TableInfo struct {
	Schema         string       `json:"schema"`
	Name           string       `json:"name"`
	Columns        []ColumnInfo `json:"columns"`
	HasTenantID    bool         `json:"hasTenantId"`
	EnableRLS      bool         `json:"enableRls"`
	ForceRLS       bool         `json:"forceRls"`
	PartitionBy    string       `json:"partitionBy,omitempty"`
	PartitionCount int          `json:"partitionCount,omitempty"`
	IndexCount     int          `json:"indexCount,omitempty"`
	ForeignKeys    []ForeignKey `json:"foreignKeys,omitempty"`
	Source         string       `json:"source"`
}

type ColumnInfo struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	NotNull bool   `json:"notNull"`
	IsPK    bool   `json:"isPk,omitempty"`
}

type ForeignKey struct {
	Column    string `json:"column"`
	RefTable  string `json:"refTable"`
	RefColumn string `json:"refColumn,omitempty"`
}

// CheckReport is returned by POST /api/checks.
type CheckReport struct {
	RanAt      time.Time         `json:"ranAt"`
	DurationMs int64             `json:"durationMs"`
	Results    []RepoCheckResult `json:"results"`
}

type RepoCheckResult struct {
	Repo          string         `json:"repo"`
	Domain        string         `json:"domain"`
	Kind          string         `json:"kind"`
	Status        string         `json:"status"` // "healthy" | "advisory" | "drift" | "error"
	CheckExitCode int            `json:"checkExitCode"`
	SyncExitCode  int            `json:"syncExitCode"`
	DurationMs    int64          `json:"durationMs"`
	DriftFiles    []string       `json:"driftFiles,omitempty"`
	Findings      []CheckFinding `json:"findings,omitempty"`
	RawCheck      string         `json:"rawCheck,omitempty"`
	RawSync       string         `json:"rawSync,omitempty"`
}

type CheckFinding struct {
	Severity string `json:"severity"` // "error" | "drift" | "advisory"
	Rule     string `json:"rule"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Message  string `json:"message"`
}

// PlanPreviewResponse is returned by POST /api/plan/sync.
type PlanPreviewResponse struct {
	Repo           string           `json:"repo"`
	RelPath        string           `json:"relPath"`
	Command        string           `json:"command"`
	ApplyHint      string           `json:"applyHint"`
	APIVersion     string           `json:"apiVersion"`
	Kind           string           `json:"kind"`
	PlanDigest     string           `json:"planDigest"`
	SnapshotDigest string           `json:"snapshotDigest"`
	FinalDigest    string           `json:"finalDigest"`
	RawPlan        string           `json:"rawPlan,omitempty"`
	Changes        []PlanFileChange `json:"changes"`
	Error          string           `json:"error,omitempty"`
}

type PlanFileChange struct {
	Path          string     `json:"path"`
	Operation     string     `json:"operation"`
	BeforeDigest  string     `json:"beforeDigest,omitempty"`
	ContentDigest string     `json:"contentDigest,omitempty"`
	Mode          string     `json:"mode,omitempty"`
	AddedLines    int        `json:"addedLines"`
	RemovedLines  int        `json:"removedLines"`
	DiffLines     []DiffLine `json:"diffLines,omitempty"`
}

type DiffLine struct {
	Kind   string `json:"kind"`
	OldNum int    `json:"oldNum,omitempty"`
	NewNum int    `json:"newNum,omitempty"`
	Text   string `json:"text"`
}

type DoctorResponse struct {
	RanAt      time.Time `json:"ranAt"`
	ExitCode   int       `json:"exitCode"`
	Output     string    `json:"output"`
	DurationMs int64     `json:"durationMs"`
}

// Phase 2: Contract compatibility check, Safe Plan Apply, and New Domain/System Scaffold Preview

type ContractRefsResponse struct {
	RelPath string   `json:"relPath"`
	RepoDir string   `json:"repoDir"`
	Refs    []string `json:"refs"`
}

type ContractCheckRequest struct {
	RelPath string `json:"relPath"`
	BaseRef string `json:"baseRef"`
}

type ContractCheckResponse struct {
	RelPath      string          `json:"relPath"`
	BaseRef      string          `json:"baseRef"`
	OK           bool            `json:"ok"`
	ExitCode     int             `json:"exitCode"`
	Summary      string          `json:"summary"`
	Issues       []ContractIssue `json:"issues,omitempty"`
	RawOutput    string          `json:"rawOutput,omitempty"`
	DiffLines    []DiffLine      `json:"diffLines,omitempty"`
	AddedLines   int             `json:"addedLines"`
	RemovedLines int             `json:"removedLines"`
	Error        string          `json:"error,omitempty"`
}

type ContractIssue struct {
	Code    string `json:"code,omitempty"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

type PlanApplyRequest struct {
	Repo       string `json:"repo"`
	PlanDigest string `json:"planDigest"`
	RawPlan    string `json:"rawPlan"`
}

type PlanApplyResponse struct {
	Repo     string `json:"repo"`
	OK       bool   `json:"ok"`
	Status   string `json:"status,omitempty"` // "applied" | "replayed" | "failed"
	ExitCode int    `json:"exitCode"`
	Output   string `json:"output"`
	Error    string `json:"error,omitempty"`
}

type PlanNewRequest struct {
	Kind   string `json:"kind"` // "domain" | "system"
	Name   string `json:"name"`
	Tenant bool   `json:"tenant"`
}

type PlanNewResponse struct {
	Kind       string           `json:"kind"`
	Name       string           `json:"name"`
	Tenant     bool             `json:"tenant"`
	Command    string           `json:"command"`
	PlanDigest string           `json:"planDigest"`
	Files      []ScaffoldedFile `json:"files,omitempty"`
	Error      string           `json:"error,omitempty"`
}

type ScaffoldedFile struct {
	Path    string `json:"path"`
	Mode    string `json:"mode"`
	Size    int    `json:"size"`
	Content string `json:"content"`
}

// Phase 3: Live Runtime Probe, Registry Snapshot, and Outbox Dead-Letter Ops

type RuntimeProbeRequest struct {
	BaseURL      string `json:"baseUrl"`
	TopologyPath string `json:"topologyPath,omitempty"`
}

type RuntimeProbeResponse struct {
	BaseURL       string           `json:"baseUrl"`
	ProbedAt      time.Time        `json:"probedAt"`
	Liveness      ProbeEndpointRes `json:"liveness"`
	Readiness     ProbeEndpointRes `json:"readiness"`
	TopologyFound bool             `json:"topologyFound"`
	Topology      *RuntimeTopology `json:"topology,omitempty"`
	Error         string           `json:"error,omitempty"`
}

type ProbeEndpointRes struct {
	URL        string         `json:"url"`
	OK         bool           `json:"ok"`
	StatusCode int            `json:"statusCode"`
	LatencyMs  int64          `json:"latencyMs"`
	Body       string         `json:"body,omitempty"`
	Checks     map[string]any `json:"checks,omitempty"`
	Error      string         `json:"error,omitempty"`
}

type RuntimeTopology struct {
	Service     string              `json:"service"`
	Target      string              `json:"target"`
	Security    string              `json:"securityMode"`
	Frozen      bool                `json:"frozen"`
	Modules     []RuntimeModuleInfo `json:"modules"`
	Bindings    []RuntimeBinding    `json:"bindings"`
	StartStages []RuntimeStage      `json:"startStages"`
}

type RuntimeModuleInfo struct {
	Name   string `json:"name"`
	Mode   string `json:"mode"` // "local" | "remote"
	Schema string `json:"schema,omitempty"`
	Routes int    `json:"routes"`
}

type RuntimeBinding struct {
	Type   string `json:"type"`
	Name   string `json:"name,omitempty"`
	Module string `json:"module"`
	Mode   string `json:"mode"` // "local" | "remote"
}

type RuntimeStage struct {
	Stage   int      `json:"stage"`
	Modules []string `json:"modules"`
}

type OutboxListRequest struct {
	Schema string `json:"schema"`
	DSN    string `json:"dsn"`
	Limit  int    `json:"limit"`
}

type OutboxDeadLetter struct {
	ID        string `json:"id"`
	Topic     string `json:"topic"`
	Attempts  string `json:"attempts,omitempty"`
	LastError string `json:"lastError,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	RawLine   string `json:"rawLine"`
}

type OutboxListResponse struct {
	Schema   string             `json:"schema"`
	OK       bool               `json:"ok"`
	ExitCode int                `json:"exitCode"`
	Items    []OutboxDeadLetter `json:"items"`
	Raw      string             `json:"raw"`
	Error    string             `json:"error,omitempty"`
}

type OutboxReplayRequest struct {
	Schema string   `json:"schema"`
	DSN    string   `json:"dsn"`
	IDs    []string `json:"ids,omitempty"`
	All    bool     `json:"all,omitempty"`
}

type OutboxReplayResponse struct {
	Schema   string `json:"schema"`
	OK       bool   `json:"ok"`
	ExitCode int    `json:"exitCode"`
	Output   string `json:"output"`
	Error    string `json:"error,omitempty"`
}

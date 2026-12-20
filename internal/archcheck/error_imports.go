package archcheck

import (
	"go/constant"
	"go/token"
	"go/types"
	"net/http"
	"path"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/internal/gen"
)

const apperrPath = "github.com/forgeplex/appkit/apperr"

// codeImports provides just the symbols needed to check the call site. It
// neither trusts generated files on disk nor resolves imports via go list.
type codeImports map[string]*types.Package

func (m codeImports) Import(name string) (*types.Package, error) {
	if pkg := m[name]; pkg != nil {
		return pkg, nil
	}
	p := types.NewPackage(name, path.Base(name))
	p.MarkComplete()
	m[name] = p
	return p, nil
}

func newCodeImports(module string, declarations []gen.ErrorDeclaration) codeImports {
	imports := codeImports{}
	add := func(pkg *types.Package, name, code string) {
		pkg.Scope().Insert(types.NewConst(token.NoPos, pkg, name, types.Typ[types.UntypedString], constant.MakeString(code)))
	}
	app := types.NewPackage(apperrPath, "apperr")
	imports[apperrPath] = app
	for name, code := range reservedCodes {
		add(app, name, code)
	}
	str, integer := types.Typ[types.String], types.Typ[types.Int]
	fn := types.NewSignatureType(nil, nil, nil,
		types.NewTuple(types.NewParam(0, app, "code", str), types.NewParam(0, app, "status", integer), types.NewParam(0, app, "message", str)),
		types.NewTuple(types.NewParam(0, app, "", types.Universe.Lookup("error").Type())), false)
	app.Scope().Insert(types.NewFunc(0, app, "New", fn))
	web := types.NewPackage("net/http", "http")
	imports["net/http"] = web
	for name, status := range httpStatuses {
		web.Scope().Insert(types.NewConst(0, web, name, types.Typ[types.UntypedInt], constant.MakeInt64(int64(status))))
	}
	for _, d := range declarations {
		dir := path.Dir(d.File)
		if dir == "contract" {
			dir = "contract/api"
		}
		key := module + "/" + dir
		pkg := imports[key]
		if pkg == nil {
			pkg = types.NewPackage(key, d.Package)
			imports[key] = pkg
		}
		add(pkg, d.Constant, d.Code)
	}
	for _, pkg := range imports {
		pkg.MarkComplete()
	}
	return imports
}

var reservedCodes = map[string]string{
	"CodeInternal":                     apperr.CodeInternal,
	"CodeInvalidArgument":              apperr.CodeInvalidArgument,
	"CodeNotFound":                     apperr.CodeNotFound,
	"CodeConflict":                     apperr.CodeConflict,
	"CodeUnauthenticated":              apperr.CodeUnauthenticated,
	"CodePermissionDenied":             apperr.CodePermissionDenied,
	"CodeUnavailable":                  apperr.CodeUnavailable,
	"CodeTxBoundary":                   apperr.CodeTxBoundary,
	"CodeIdempotency":                  apperr.CodeIdempotency,
	"CodeIdempotencyResultUnavailable": apperr.CodeIdempotencyResultUnavailable,
	"CodeMigrationDrift":               apperr.CodeMigrationDrift,
	"CodeStepUpRequired":               apperr.CodeStepUpRequired,
}

var httpStatuses = map[string]int{
	"StatusContinue":                      http.StatusContinue,
	"StatusSwitchingProtocols":            http.StatusSwitchingProtocols,
	"StatusProcessing":                    http.StatusProcessing,
	"StatusEarlyHints":                    http.StatusEarlyHints,
	"StatusOK":                            http.StatusOK,
	"StatusCreated":                       http.StatusCreated,
	"StatusAccepted":                      http.StatusAccepted,
	"StatusNonAuthoritativeInfo":          http.StatusNonAuthoritativeInfo,
	"StatusNoContent":                     http.StatusNoContent,
	"StatusResetContent":                  http.StatusResetContent,
	"StatusPartialContent":                http.StatusPartialContent,
	"StatusMultiStatus":                   http.StatusMultiStatus,
	"StatusAlreadyReported":               http.StatusAlreadyReported,
	"StatusIMUsed":                        http.StatusIMUsed,
	"StatusMultipleChoices":               http.StatusMultipleChoices,
	"StatusMovedPermanently":              http.StatusMovedPermanently,
	"StatusFound":                         http.StatusFound,
	"StatusSeeOther":                      http.StatusSeeOther,
	"StatusNotModified":                   http.StatusNotModified,
	"StatusUseProxy":                      http.StatusUseProxy,
	"StatusTemporaryRedirect":             http.StatusTemporaryRedirect,
	"StatusPermanentRedirect":             http.StatusPermanentRedirect,
	"StatusBadRequest":                    http.StatusBadRequest,
	"StatusUnauthorized":                  http.StatusUnauthorized,
	"StatusPaymentRequired":               http.StatusPaymentRequired,
	"StatusForbidden":                     http.StatusForbidden,
	"StatusNotFound":                      http.StatusNotFound,
	"StatusMethodNotAllowed":              http.StatusMethodNotAllowed,
	"StatusNotAcceptable":                 http.StatusNotAcceptable,
	"StatusProxyAuthRequired":             http.StatusProxyAuthRequired,
	"StatusRequestTimeout":                http.StatusRequestTimeout,
	"StatusConflict":                      http.StatusConflict,
	"StatusGone":                          http.StatusGone,
	"StatusLengthRequired":                http.StatusLengthRequired,
	"StatusPreconditionFailed":            http.StatusPreconditionFailed,
	"StatusRequestEntityTooLarge":         http.StatusRequestEntityTooLarge,
	"StatusRequestURITooLong":             http.StatusRequestURITooLong,
	"StatusUnsupportedMediaType":          http.StatusUnsupportedMediaType,
	"StatusRequestedRangeNotSatisfiable":  http.StatusRequestedRangeNotSatisfiable,
	"StatusExpectationFailed":             http.StatusExpectationFailed,
	"StatusTeapot":                        http.StatusTeapot,
	"StatusMisdirectedRequest":            http.StatusMisdirectedRequest,
	"StatusUnprocessableEntity":           http.StatusUnprocessableEntity,
	"StatusLocked":                        http.StatusLocked,
	"StatusFailedDependency":              http.StatusFailedDependency,
	"StatusTooEarly":                      http.StatusTooEarly,
	"StatusUpgradeRequired":               http.StatusUpgradeRequired,
	"StatusPreconditionRequired":          http.StatusPreconditionRequired,
	"StatusTooManyRequests":               http.StatusTooManyRequests,
	"StatusRequestHeaderFieldsTooLarge":   http.StatusRequestHeaderFieldsTooLarge,
	"StatusUnavailableForLegalReasons":    http.StatusUnavailableForLegalReasons,
	"StatusInternalServerError":           http.StatusInternalServerError,
	"StatusNotImplemented":                http.StatusNotImplemented,
	"StatusBadGateway":                    http.StatusBadGateway,
	"StatusServiceUnavailable":            http.StatusServiceUnavailable,
	"StatusGatewayTimeout":                http.StatusGatewayTimeout,
	"StatusHTTPVersionNotSupported":       http.StatusHTTPVersionNotSupported,
	"StatusVariantAlsoNegotiates":         http.StatusVariantAlsoNegotiates,
	"StatusInsufficientStorage":           http.StatusInsufficientStorage,
	"StatusLoopDetected":                  http.StatusLoopDetected,
	"StatusNotExtended":                   http.StatusNotExtended,
	"StatusNetworkAuthenticationRequired": http.StatusNetworkAuthenticationRequired,
}

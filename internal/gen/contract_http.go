package gen

import (
	"bytes"
	"fmt"
	"strings"
)

// 契约的 HTTP 形态唯一：POST + JSON body，错误一律 problem+json。
// client.gen.go 与 server.gen.go 由同一份 contractDoc 渲染，编解码只有一份约定。

// renderUnaryEncoder scopes the private views to generated HTTP requests.
// The JSON encoder applies the same conversion inside arrays of any rank.
func renderUnaryEncoder(b *bytes.Buffer, views []typeDef, suffix string) string {
	if len(views) == 0 {
		return "json.Marshal(req)"
	}
	name := "unaryOptions" + suffix
	fmt.Fprintf(b, "var %s = json.WithMarshalers(json.JoinMarshalers(\n", name)
	for _, view := range views {
		fmt.Fprintf(b, "json.MarshalFunc(func(v %s)([]byte,error){return json.Marshal(unaryInput%s(v))}),\n", view.Name, view.Name)
	}
	b.WriteString("))\n\n")
	return "json.Marshal(req, " + name + ")"
}

// renderClient 渲染 client.gen.go：Service 的远程绑定，实现同一接口。
// 方法体经 contract.Call（与进程内 wrapper 共享边界语义），幂等方法
// 对 CodeUnavailable 做有界重试。
func renderClient(doc *contractDoc) []byte {
	needRetry := false
	needBytes := false
	for _, m := range doc.Methods {
		if m.Idempotent {
			needRetry = true
		}
		if len(m.Request) > 0 {
			needBytes = true
		}
	}

	var b bytes.Buffer
	b.WriteString(header)
	fmt.Fprintf(&b, "package %s\n\n", doc.Package)
	b.WriteString("import (\n")
	if needBytes {
		b.WriteString("\t\"bytes\"\n\t\"encoding/json/v2\"\n")
	}
	b.WriteString("\t\"context\"\n\t\"net/http\"\n\t\"strings\"\n")
	if needRetry {
		b.WriteString("\t\"time\"\n")
	}
	b.WriteString(`
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract"
)

`)

	fmt.Fprintf(&b, "// Client 是 %s 契约的远程绑定：与进程内 wrapper（wrap.gen.go）实现\n", doc.System)
	b.WriteString("// 同一个 Service 接口，方法体同样经 contract.Call——事务守卫、ctx 防火墙、\n// 超时与错误规范化在两种部署形态下完全一致（DESIGN §5.3）。\n")
	b.WriteString("type Client struct {\n\tbase string\n\thc   *http.Client\n}\n\n")

	b.WriteString(`// NewSecureClient 返回显式认证的 HTTPS 契约 client。Audience 与服务凭证
// provider 必填；每次尝试取新凭证，拒绝过期凭证、不安全 transport 和重定向。
// caller 由服务 JWT 的 subject 决定，不接受调用方伪造的 caller 或用户凭证。
// TenantID 经 contract ctx 防火墙传给 provider，由其明确授权委托。
func NewSecureClient(base string, opts contract.SecureClientOptions) (*Client, error) {
	hc, err := contract.NewSecureHTTPClient(base, opts)
	if err != nil {
		return nil, err
	}
	return &Client{base: strings.TrimSuffix(base, "/"), hc: hc}, nil
}

`)

	b.WriteString("// 编译期断言：Client 与 Service 漂移时本包编译失败。\nvar _ Service = (*Client)(nil)\n\n")

	encoder := renderUnaryEncoder(&b, doc.unaryViews(), "")
	for _, m := range doc.Methods {
		renderClientMethod(&b, doc, m, encoder)
	}

	renderDo(&b)
	if needRetry {
		renderRetry(&b)
	}
	return b.Bytes()
}

// renderClientMethod 渲染一个 client 方法。四种形态：req/resp 有无 ×
// 幂等（外包 retryUnavailable）与否。
func renderClientMethod(b *bytes.Buffer, doc *contractDoc, m methodDef, encoder string) {
	hasReq := len(m.Request) > 0
	hasResp := len(m.Response) > 0
	respType := m.Name + "Reply"
	if !hasResp {
		respType = "struct{}"
	}

	sig := fmt.Sprintf("%s(ctx context.Context", m.Name)
	if hasReq {
		sig += ", req " + m.Name + "Request"
	}
	sig += ")"
	if hasResp {
		sig += fmt.Sprintf(" (%s, error)", respType)
	} else {
		sig += " error"
	}

	fmt.Fprintf(b, "func (c *Client) %s {\n", sig)
	call := fmt.Sprintf("contract.Call(ctx, %q, %q, 0, func(ctx context.Context) (%s, error) {\n", doc.System, m.Name, respType)
	body := ""
	if hasReq {
		body = fmt.Sprintf(`		body, err := %s
		if err != nil {
			return %s{}, apperr.Internal(err)
		}
		hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+%q, bytes.NewReader(body))
`, encoder, respType, m.Path)
	} else {
		body = fmt.Sprintf(`		hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+%q, http.NoBody)
`, m.Path)
	}
	if doc.Operations != nil && hasReq {
		body = fmt.Sprintf("if err:=req.validateInput();err!=nil{return %s{},err}\n", respType) + body
	}
	response := "do[" + respType + "](c.hc, hreq)"
	if len(doc.Operations) > 0 {
		response = "checked" + m.Name + "(" + response + ")"
	}
	body += fmt.Sprintf(`		if err != nil {
			return %s{}, apperr.Internal(err)
		}
		hreq.Header.Set("Content-Type", "application/json")
		return %s
	})`, respType, response)
	switch {
	case hasResp && m.Idempotent:
		fmt.Fprintf(b, "\treturn retryUnavailable(ctx, func() (%s, error) {\n\t\treturn %s\n\t})\n}\n\n", respType, call+body)
	case hasResp:
		fmt.Fprintf(b, "\treturn %s\n}\n\n", call+body)
	case m.Idempotent:
		fmt.Fprintf(b, "\t_, err := retryUnavailable(ctx, func() (struct{}, error) {\n\t\treturn %s\n\t})\n\treturn err\n}\n\n", call+body)
	default:
		fmt.Fprintf(b, "\t_, err := %s\n\treturn err\n}\n\n", call+body)
	}
}

// renderDo 渲染共享的 HTTP 执行与解码 helper。
func renderDo(b *bytes.Buffer) {
	b.WriteString(`// do 执行一次 HTTP 调用并按契约约定解码：200 解析 JSON 响应体，其余
// 状态一律经 apperr.FromProblem 重建错误——错误身份 = 错误码，跨网络重建后
// apperr.Is 判定与进程内一致。网络层故障折叠为 CodeUnavailable（可重试信号）。
func do[T any](hc *http.Client, hreq *http.Request) (T, error) {
	var zero T
	resp, err := hc.Do(hreq)
	if err != nil {
		if apperr.Is(err, apperr.CodeUnauthenticated) || apperr.Is(err, apperr.CodePermissionDenied) || apperr.Is(err, apperr.CodeInvalidArgument) {
			return zero, apperr.From(err)
		}
		return zero, apperr.Unavailable(err)
	}
	return contract.DecodeUnaryResponse[T](resp)
}

`)
}

// renderRetry 渲染幂等方法的有界重试 helper（仅当存在幂等方法时生成）。
func renderRetry(b *bytes.Buffer) {
	b.WriteString(`// 重试策略是合约的一部分，不由调用点自由发挥：次数封顶、间隔固定。
const (
	retryMaxAttempts = 3
	retryBackoff     = 100 * time.Millisecond
)

// retryUnavailable 仅包裹声明了 idempotent 的契约方法：只有失败是可重试信号
// （CodeUnavailable——网络错误、502–504、对端超时，契约边界统一折叠）才再试，
// 其余错误码是确定性的业务结果，重试只会放大伤害。非幂等方法不生成此调用——
// 「重复执行是否安全」是方法的语义属性，声明在 contract.yaml 里。
func retryUnavailable[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	v, err := fn()
	for attempt := 1; attempt < retryMaxAttempts && err != nil && apperr.Is(err, apperr.CodeUnavailable); attempt++ {
		timer := time.NewTimer(retryBackoff * time.Duration(attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return v, err
		case <-timer.C:
		}
		v, err = fn()
	}
	return v, err
}
`)
}

// renderServer 渲染 server.gen.go：把 Service 暴露为 HTTP，与 client.gen.go
// 互为镜像。提供方装配：NewHTTPHandler(WrapService(impl, 0))——wrapper 在
// 边界内侧再经一次 contract.Call，两种部署形态语义对齐。
func renderServer(doc *contractDoc) []byte {
	var b bytes.Buffer
	b.WriteString(header)
	fmt.Fprintf(&b, "package %s\n\n", doc.Package)
	b.WriteString("import (\n\t\"github.com/forgeplex/appkit/contract/wire\"\n")
	b.WriteString(`	"encoding/json"
	"net/http"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

`)

	b.WriteString("// NewHTTPHandler decodes published method requests. Generated domain modules mount only\n// methods marked internalRPC. The host authenticates service identities before dispatch.\n")
	b.WriteString("func NewHTTPHandler(svc Service) http.Handler {\n\tmux := http.NewServeMux()\n")
	for _, m := range doc.Methods {
		fmt.Fprintf(&b, "\tmux.HandleFunc(%q, func(w http.ResponseWriter, r *http.Request) {\n", "POST "+m.Path)
		hasReq := len(m.Request) > 0
		call := "svc." + m.Name + "(r.Context()"
		if hasReq {
			call += ", req"
		}
		call += ")"
		if doc.Operations != nil {
			if hasReq {
				b.WriteString("fields,decodeErr:=")
			} else {
				b.WriteString("_,decodeErr:=")
			}
			fmt.Fprintf(&b, "wire.ReadFields(r.Body,%s)\nif decodeErr!=nil{apperr.WriteProblem(w,decodeErr);return}\n", fieldRules(m.Request))
			if hasReq {
				fmt.Fprintf(&b, "var req %sRequest\n", m.Name)
				var bindings strings.Builder
				bindFields(&bindings, m.Request, "req", "apperr.WriteProblem(w,err);return")
				b.WriteString(bindings.String())
				b.WriteString("if err:=req.validateInput();err!=nil{apperr.WriteProblem(w,err);return}\n")
			}
		} else {
			renderUnaryDecode(&b, m.Name+"Request", hasReq)
		}
		if len(m.Response) > 0 {
			if len(doc.Operations) > 0 {
				call = "checked" + m.Name + "(" + call + ")"
			}
			fmt.Fprintf(&b, "\t\treply, err := %s\n", call)
			b.WriteString("\t\tif err != nil {\n\t\t\tapperr.WriteProblem(w, err)\n\t\t\treturn\n\t\t}\n")
			b.WriteString("\t\twriteJSON(w, reply)\n")
		} else {
			fmt.Fprintf(&b, "\t\tif err := %s; err != nil {\n", call)
			b.WriteString("\t\t\tapperr.WriteProblem(w, err)\n\t\t\treturn\n\t\t}\n")
			// 仅 error 方法成功也写 200 + 空对象：client 侧解码形态唯一。
			b.WriteString("\t\twriteJSON(w, struct{}{})\n")
		}
		b.WriteString("\t})\n")
	}
	b.WriteString("\treturn serve(mux)\n}\n\n")
	b.WriteString(`// serve 保留 legacy/dev 的白名单传输行为，不是认证边界。严格 App 在最外层
// 清掉 unsigned 身份头，并由服务验证器重建 ctx；生产须挂 MountInternalService。
// 裸挂时从头提取的 callctx.Meta 仍不可信，不可据此授权。
// request id 的生成与响应回写仍是外层中间件的职责，这里不越权。
func serve(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(callctx.Merge(r.Context(), callctx.Extract(r.Header.Get))))
	})
}

`)
	b.WriteString(`// writeJSON 是成功响应的唯一出口。
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
`)
	return b.Bytes()
}

// Published requests have the same envelope rules for both contract versions.
func renderUnaryDecode(b *bytes.Buffer, requestType string, hasRequest bool) {
	dst := "nil"
	if hasRequest {
		fmt.Fprintf(b, "var req %s\n", requestType)
		dst = "&req"
	}
	fmt.Fprintf(b, "if err:=wire.ReadUnary(r.Body,%s);err!=nil{apperr.WriteProblem(w,err);return}\n", dst)
}

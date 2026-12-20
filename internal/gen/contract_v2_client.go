package gen

import (
	"bytes"
	"fmt"
)

func renderClientV2(doc *contractDocV2) []byte {
	var b bytes.Buffer
	b.WriteString(header)
	fmt.Fprintf(&b, "package %s\n\n", doc.Package)
	b.WriteString("import (\n\t\"context\"\n")
	if hasV2Unary(doc) {
		if hasV2UnaryRequest(doc) {
			b.WriteString("\t\"bytes\"\n\t\"encoding/json/v2\"\n")
		}
		b.WriteString("\t\"net/http\"\n\t\"strings\"\n\t\"time\"\n")
	}
	b.WriteString("\n\t\"github.com/forgeplex/appkit/contract\"\n")
	for _, m := range doc.Methods {
		if m.Permission != "" {
			b.WriteString("\t\"github.com/forgeplex/appkit/contract/delegation\"\n")
			break
		}
	}
	if hasV2Streaming(doc) {
		b.WriteString("\t\"github.com/forgeplex/appkit/httpserver\"\n")
	}
	if hasV2Unary(doc) || hasV2ServerStream(doc) {
		b.WriteString("\t\"github.com/forgeplex/appkit/apperr\"\n")
	}
	b.WriteString(")\n\n")

	if hasV2Unary(doc) {
		renderV2UnaryWrapper(&b, doc)
		renderV2HTTPClient(&b, doc)
		renderV2HTTPDo(&b)
		if hasV2IdempotentUnary(doc) {
			renderV2Retry(&b)
		}
	}
	if hasV2Streaming(doc) {
		renderV2LocalStreamingClient(&b, doc)
		renderV2SSEClient(&b, doc)
		if hasV2ServerStream(doc) {
			renderServerStreamProxy(&b, doc)
		}
	}
	if hasV2BidiStream(doc) {
		renderV2WebSocketClient(&b, doc)
	}
	return b.Bytes()
}

func renderV2SSEClient(b *bytes.Buffer, doc *contractDocV2) {
	for _, m := range doc.Methods {
		if m.Kind != "server_stream" {
			continue
		}
		request, response := v2RequestType(m), v2ResponseType(m)
		param, arg := "", "struct{}{}"
		if m.hasRequest() {
			param, arg = ", req "+request, "req"
		}
		fmt.Fprintf(b, "// Dial%sSSEV2 opens the secure remote receive-only Server Stream for %s.\n// cfg.LastEventID is the application-owned resume cursor; this client does not reconnect or replay.\nfunc Dial%sSSEV2(ctx context.Context, address string, cfg httpserver.SSEClientConfig, secure contract.SecureClientOptions%s) (contract.ServerStream[httpserver.SSEEvent[%s]], error) {\n", m.Name, m.Path, m.Name, param, response)
		fmt.Fprintf(b, "\tcfg.System, cfg.Method = %q, %q\n", doc.System, m.Name)
		fmt.Fprintf(b, "\treturn httpserver.DialSecureSSE[%s, %s](ctx, address, cfg, secure, %s)\n}\n\n", request, response, arg)
	}
}

func renderV2WebSocketClient(b *bytes.Buffer, doc *contractDocV2) {
	for _, m := range doc.Methods {
		if m.Kind != "bidi_stream" {
			continue
		}
		request, response := v2RequestType(m), v2ResponseType(m)
		fmt.Fprintf(b, "// Dial%sWebSocketV2 opens the secure remote Bidi Stream for %s.\nfunc Dial%sWebSocketV2(ctx context.Context, address string, cfg httpserver.WebSocketConfig, secure contract.SecureClientOptions) (contract.ClientStream[%s, %s], error) {\n", m.Name, m.Path, m.Name, request, response)
		fmt.Fprintf(b, "\tcfg.System, cfg.Method = %q, %q\n", doc.System, m.Name)
		fmt.Fprintf(b, "\treturn httpserver.DialSecureWebSocket[%s, %s](ctx, address, cfg, secure)\n}\n\n", request, response)
	}
}

func hasV2UnaryRequest(doc *contractDocV2) bool {
	for _, m := range doc.Methods {
		if m.Kind == "unary" && m.hasRequest() {
			return true
		}
	}
	return false
}

func hasV2IdempotentUnary(doc *contractDocV2) bool {
	for _, m := range doc.Methods {
		if m.Kind == "unary" && m.Idempotent {
			return true
		}
	}
	return false
}

func renderV2UnaryWrapper(b *bytes.Buffer, doc *contractDocV2) {
	b.WriteString("// TimeoutsV2 sets the same per-method limits for local and remote unary calls.\n// A nonpositive field uses Default, then contract.DefaultTimeout.\ntype TimeoutsV2 struct {\nDefault time.Duration\n")
	for _, m := range doc.Methods {
		if m.Kind == "unary" {
			fmt.Fprintf(b, "%sTimeout time.Duration\n", m.Name)
		}
	}
	b.WriteString("}\nfunc(t TimeoutsV2)limit(d time.Duration)time.Duration{if d>0{return d};return t.Default}\n\n")
	b.WriteString("// wrappedServiceV2 applies contract.Call to V2 unary implementations.\ntype wrappedServiceV2 struct { inner ServiceV2; limits TimeoutsV2 }\n\n")
	b.WriteString("// WrapServiceV2 applies the standard contract boundary.\nfunc WrapServiceV2(inner ServiceV2, limits TimeoutsV2) ServiceV2 {\nreturn wrappedServiceV2{inner: inner, limits: limits}\n}\n\n")
	for _, m := range doc.Methods {
		if m.Kind != "unary" {
			continue
		}
		request := ""
		callArg := ""
		if m.hasRequest() {
			request = ", req " + v2RequestType(m)
			callArg = ", req"
		}
		if m.hasResponse() {
			resp := v2ResponseType(m)
			fmt.Fprintf(b, "func (w wrappedServiceV2) %s(ctx context.Context%s) (%s, error) {\n", m.Name, request, resp)
			fmt.Fprintf(b, "\treturn %s, w.limits.limit(w.limits.%sTimeout), func(ctx context.Context) (%s, error) { return w.inner.%s(ctx%s) })\n}\n\n", unaryCall(doc.System, m.Name, m.Permission), m.Name, resp, m.Name, callArg)
		} else {
			fmt.Fprintf(b, "func (w wrappedServiceV2) %s(ctx context.Context%s) error {\n", m.Name, request)
			fmt.Fprintf(b, "\t_, err := %s, w.limits.limit(w.limits.%sTimeout), func(ctx context.Context) (struct{}, error) { return struct{}{}, w.inner.%s(ctx%s) })\n\treturn err\n}\n\n", unaryCall(doc.System, m.Name, m.Permission), m.Name, m.Name, callArg)
		}
	}
}

func renderV2HTTPClient(b *bytes.Buffer, doc *contractDocV2) {
	b.WriteString("// ClientV2 is the generated remote binding for V2 Unary methods.\ntype ClientV2 struct { base string; hc *http.Client; limits TimeoutsV2 }\n\n")
	b.WriteString("// NewSecureClientV2 creates the authenticated HTTPS client for V2 Unary methods.\nfunc NewSecureClientV2(base string, opts contract.SecureClientOptions, limits TimeoutsV2) (*ClientV2, error) {\n\thc, err := contract.NewSecureHTTPClient(base, opts)\n\tif err != nil { return nil, err }\n\treturn &ClientV2{base: strings.TrimSuffix(base, \"/\"), hc: hc, limits:limits}, nil\n}\n\n")
	b.WriteString("var _ ServiceV2 = (*ClientV2)(nil)\n\n")
	encoder := renderUnaryEncoder(b, doc.unaryViews(), "V2")
	for _, m := range doc.Methods {
		if m.Kind == "unary" {
			renderV2UnaryClientMethod(b, doc, m, encoder)
		}
	}
}

func renderV2UnaryClientMethod(b *bytes.Buffer, doc *contractDocV2, m methodDefV2, encoder string) {
	request := ""
	if m.hasRequest() {
		request = ", req " + v2RequestType(m)
	}
	resultType := v2ResponseType(m)
	if !m.hasResponse() {
		resultType = "struct{}"
	}
	call := fmt.Sprintf("contract.Call(ctx, %q, %q, c.limits.limit(c.limits.%sTimeout), func(ctx context.Context) (%s, error) {\n", doc.System, m.Name, m.Name, resultType)
	if m.hasRequest() {
		fmt.Fprintf(b, "func (c *ClientV2) %s(ctx context.Context%s) %s {\n", m.Name, request, v2UnaryResult(m))
		fmt.Fprintf(b, "\tcall := func() (%s, error) {\n\t\treturn %s", resultType, call)
		fmt.Fprintf(b, "\t\tbody, err := %s\n\t\tif err != nil { return %s{}, apperr.Internal(err) }\n\t\threq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+%q, bytes.NewReader(body))\n", encoder, resultType, m.Path)
	} else {
		fmt.Fprintf(b, "func (c *ClientV2) %s(ctx context.Context) %s {\n", m.Name, v2UnaryResult(m))
		fmt.Fprintf(b, "\tcall := func() (%s, error) {\n\t\treturn %s", resultType, call)
		fmt.Fprintf(b, "\t\threq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+%q, http.NoBody)\n", m.Path)
	}
	fmt.Fprintf(b, "\t\tif err != nil { return %s{}, apperr.Internal(err) }\n\t\threq.Header.Set(\"Content-Type\", \"application/json\")\n\t\treturn doV2[%s](c.hc, hreq)\n\t})\n\t}\n", resultType, resultType)
	if m.Idempotent {
		if !m.hasResponse() {
			b.WriteString("\t_, err := retryUnavailableV2(ctx, call)\n\treturn err\n}\n\n")
		} else {
			b.WriteString("\treturn retryUnavailableV2(ctx, call)\n}\n\n")
		}
	} else if !m.hasResponse() {
		b.WriteString("\t_, err := call()\n\treturn err\n}\n\n")
	} else {
		b.WriteString("\treturn call()\n}\n\n")
	}
}

func v2UnaryResult(m methodDefV2) string {
	if !m.hasResponse() {
		return "error"
	}
	return "(" + v2ResponseType(m) + ", error)"
}

func renderV2HTTPDo(b *bytes.Buffer) {
	b.WriteString(`func doV2[T any](hc *http.Client, hreq *http.Request) (T, error) {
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

func renderV2Retry(b *bytes.Buffer) {
	b.WriteString(`func retryUnavailableV2[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	value, err := fn()
	for attempt := 1; attempt < 3 && err != nil && apperr.Is(err, apperr.CodeUnavailable); attempt++ {
		timer := time.NewTimer(100 * time.Millisecond * time.Duration(attempt))
		select {
		case <-ctx.Done(): timer.Stop(); return value, err
		case <-timer.C:
		}
		value, err = fn()
	}
	return value, err
}
`)
}

func renderV2LocalStreamingClient(b *bytes.Buffer, doc *contractDocV2) {
	b.WriteString("// StreamReaderV2 preserves the generated receive-only API and shares the contract Server Stream capability.\ntype StreamReaderV2[T any] interface { contract.ServerStream[T] }\n\ntype streamReaderV2[T any] struct { inner contract.ClientStream[struct{}, T] }\nfunc (r streamReaderV2[T]) Recv(ctx context.Context) (T, error) { return r.inner.Recv(ctx) }\nfunc (r streamReaderV2[T]) Close() error { return r.inner.Close() }\n\ntype streamSenderAdapterV2[T any] struct { peer contract.Stream[T, struct{}] }\nfunc (s streamSenderAdapterV2[T]) Send(ctx context.Context, value T) error { return s.peer.Send(ctx, value) }\n\n")
	for _, m := range doc.Methods {
		switch m.Kind {
		case "server_stream":
			request := ""
			arg := ""
			if m.hasRequest() {
				request = ", req " + v2RequestType(m)
				arg = ", req"
			}
			fmt.Fprintf(b, "// Open%sLocalV2 opens a typed local Server Stream; cursor remains application-owned.\nfunc Open%sLocalV2(ctx context.Context, cursor string, cfg contract.StreamConfig, svc StreamingServiceV2%s) (StreamReaderV2[%s], error) {\n", m.Name, m.Name, request, v2ResponseType(m))
			fmt.Fprintf(b, "\tstream, err := contract.OpenLocal[struct{}, %s](ctx, %q, %q, cfg, func(ctx context.Context, peer contract.Stream[%s, struct{}]) error { return svc.%s(ctx, cursor%s, streamSenderAdapterV2[%s]{peer: peer}) })\n", v2ResponseType(m), doc.System, m.Name, v2ResponseType(m), m.Name, arg, v2ResponseType(m))
			fmt.Fprintf(b, "\tif err != nil { return nil, err }\n\treturn streamReaderV2[%s]{inner: stream}, nil\n}\n\n", v2ResponseType(m))
		case "bidi_stream":
			fmt.Fprintf(b, "// Open%sLocalV2 opens a typed local Bidi Stream.\nfunc Open%sLocalV2(ctx context.Context, cfg contract.StreamConfig, svc StreamingServiceV2) (contract.ClientStream[%s, %s], error) {\n", m.Name, m.Name, v2RequestType(m), v2ResponseType(m))
			fmt.Fprintf(b, "\treturn contract.OpenLocal[%s, %s](ctx, %q, %q, cfg, func(ctx context.Context, peer contract.Stream[%s, %s]) error { return svc.%s(ctx, peer) })\n}\n\n", v2RequestType(m), v2ResponseType(m), doc.System, m.Name, v2ResponseType(m), v2RequestType(m), m.Name)
		}
	}
}

// The narrow interface deliberately excludes bidi methods. A mixed contract
// still needs an explicit bidi implementation to satisfy StreamingServiceV2.
func renderServerStreamProxy(b *bytes.Buffer, doc *contractDocV2) {
	b.WriteString("// ServerStreamServiceV2 is the server-stream subset of StreamingServiceV2.\n" + "type ServerStreamServiceV2 interface {\n")
	var methods bytes.Buffer
	for _, m := range doc.Methods {
		if m.Kind != "server_stream" {
			continue
		}
		param, arg := "", "struct{}{}"
		if m.hasRequest() {
			param = ", req " + v2RequestType(m)
			arg = "req"
		}
		signature := fmt.Sprintf("%s(ctx context.Context, cursor string%s, sender StreamSenderV2[%s]) error", m.Name, param, v2ResponseType(m))
		fmt.Fprintln(b, signature)
		fmt.Fprintf(&methods, "func (c *ServerStreamClientV2) %s {\n", signature)
		methods.WriteString("if c==nil || sender==nil {return apperr.InvalidArgument(\"missing server stream client or sender\")}\n")
		fmt.Fprintf(&methods, "return httpserver.ForwardSSE(ctx,c.proxy,%q,%q,%q,cursor,%s,sender.Send)\n}\n", doc.System, m.Name, m.Path, arg)
	}
	b.WriteString(`}
type ServerStreamClientV2 struct {proxy *httpserver.SSEProxy}
var _ ServerStreamServiceV2 = (*ServerStreamClientV2)(nil)
var _ ServerStreamServiceV2 = (StreamingServiceV2)(nil)
func NewServerStreamClientV2(origin string,cfg httpserver.SSEClientConfig,secure contract.SecureClientOptions)(*ServerStreamClientV2,error){
 proxy,err:=httpserver.NewSSEProxy(origin,cfg,secure)
 if err!=nil{return nil,err}
 return &ServerStreamClientV2{proxy:proxy},nil
}
`)
	b.Write(methods.Bytes())
}

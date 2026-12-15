package consumer_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"example.test/contracts/sample"
	"example.test/reusable"
	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/authn"
	"github.com/forgeplex/appkit/contract"
)

type memory struct{ items sync.Map }

func (m *memory) Insert(_ context.Context, key, title string) (string, error) {
	v, _ := m.items.LoadOrStore(key, title)
	return v.(string), nil
}
func (m *memory) Read(_ context.Context, key string) (string, error) {
	v, ok := m.items.Load(key)
	if !ok {
		return "", apperr.NotFound("item")
	}
	return v.(string), nil
}

func TestMemory(t *testing.T) { exercise(t, new(memory)) }

func exercise(t *testing.T, store reusable.Store) {
	ctx := t.Context()
	local := sample.WrapService(reusable.Service{Store: store}, 3*time.Second)
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context, appkit.ServicePrincipal, authn.ServiceDelegation) error { return nil }
	signer, err := authn.NewServiceSigner(authn.ServiceSignerOptions{Issuer: "example", Subject: "consumer", KeyID: "k1", Key: priv, TTL: time.Minute, AuthorizeDelegation: allow})
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := authn.NewServiceVerifier(authn.ServiceVerifierOptions{Audience: "sample", Issuers: map[string]authn.ServiceIssuer{"example": {Keys: map[string]ed25519.PublicKey{"k1": pub}, Subjects: []string{"consumer"}}}, AuthorizeDelegation: allow})
	if err != nil {
		t.Fatal(err)
	}
	module := appkit.ModuleFunc("catalog", func(reg *appkit.Registry) error {
		reg.MountInternalService("/", sample.NewHTTPHandler(local))
		return nil
	})
	gateway := appkit.New([]appkit.Module{module}, appkit.Security(appkit.SecurityInternalService), appkit.Middleware(verifier.Middleware))
	if err := gateway.BuildHandlers(ctx); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(gateway.Handler())
	defer server.Close()
	unsigned, err := server.Client().Post(server.URL+"/create", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	unsigned.Body.Close()
	if unsigned.StatusCode != 401 {
		t.Fatalf("unsigned request returned %d", unsigned.StatusCode)
	}
	receive := onDelivery(local)
	remote, err := sample.NewSecureClient(server.URL, contract.SecureClientOptions{
		Audience: "sample", HTTPClient: server.Client(),
		Credentials: contract.ServiceCredentialProviderFunc(func(ctx context.Context, scope contract.ServiceScope) (contract.ServiceCredential, error) {
			token, err := signer.Sign(ctx, scope.Audience, authn.ServiceDelegation{})
			return contract.ServiceCredential{Token: token, ExpiresAt: time.Now().Add(time.Minute)}, err
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		writer, reader sample.Service
	}{{"embedded", local, remote}, {"signed", remote, local}} {
		t.Run(tc.name, func(t *testing.T) {
			command := sample.CreateItemRequest{Key: tc.name, Title: "first"}
			first, err := tc.writer.CreateItem(ctx, command)
			if err != nil || first.Title != "first" {
				t.Fatalf("create: %v %v", first, err)
			}
			payload, err := json.Marshal(command)
			if err != nil {
				t.Fatal(err)
			}
			event := appkit.Event{ID: tc.name, Topic: "item.create", Payload: payload}
			if err := receive(ctx, event); err != nil {
				t.Fatal(err)
			}
			command.Title = "other"
			if _, err := tc.writer.CreateItem(ctx, command); err == nil || apperr.From(err).Status() != 409 {
				t.Fatal("accepted conflicting replay")
			}
			q := sample.GetItemRequest{Key: tc.name}
			samples := make([]time.Duration, 100)
			for i := range samples {
				start := time.Now()
				got, err := tc.reader.GetItem(ctx, q)
				samples[i] = time.Since(start)
				if err != nil || got.Title != "first" {
					t.Fatalf("read: %v %v", got, err)
				}
			}
			slices.Sort(samples)
			t.Logf("read after %s write: p50=%s p95=%s", tc.name, samples[49], samples[94])
		})
	}
}

// The message consumer crosses the same contract as the HTTP client.
func onDelivery(svc sample.Service) appkit.EventHandler {
	return func(ctx context.Context, event appkit.Event) error {
		var in sample.CreateItemRequest
		if err := json.Unmarshal(event.Payload, &in); err != nil {
			return err
		}
		_, err := svc.CreateItem(ctx, in)
		return err
	}
}

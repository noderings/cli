package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/noderings/cli/internal/api"
	generated "github.com/noderings/cli/internal/api/generated"
)

const testOrderID = "8a6f2a52-7a39-4c43-9f35-0f2f8c1d6e01"

// fakeRegistrar is a minimal /v1/registrar API. Handlers can be replaced per test.
type fakeRegistrar struct {
	mu       sync.Mutex
	requests []string
	bodies   map[string]map[string]any
	handlers map[string]func(w http.ResponseWriter, r *http.Request)
	polls    int
}

func newFakeRegistrar(t *testing.T) (*fakeRegistrar, *domainEnv, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	f := &fakeRegistrar{bodies: map[string]map[string]any{}, handlers: map[string]func(http.ResponseWriter, *http.Request){}}
	f.handlers["POST /v1/registrar/orders"] = jsonReply(`{"id":"` + testOrderID + `","state":"DOMAIN_ORDER_STATE_QUOTED"}`)
	f.handlers["POST /v1/registrar/orders/"+testOrderID+"/price"] = jsonReply(`{"orderId":"` + testOrderID + `","currency":"USD",
		"lines":[{"domainName":"example.com","kind":"DOMAIN_ORDER_ITEM_KIND_REGISTER","years":1,"subtotal":"10.46","renewalPrice":"12.00","available":true}],
		"subtotal":"10.46","taxAmount":"2.20","total":"12.66","termsVersion":"2026-12-01","termsUrl":"/legal/domain-terms",
		"mitConsentRequired":true,"mitConsentText":"Charge this card automatically to renew."}`)
	f.handlers["GET /v1/registrar/orders/"+testOrderID] = func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.polls++
		n := f.polls
		f.mu.Unlock()
		state, item := "DOMAIN_ORDER_STATE_QUOTED", "DOMAIN_ORDER_ITEM_STATE_PENDING"
		switch {
		case n == 2:
			state = "DOMAIN_ORDER_STATE_PROCESSING"
		case n >= 3:
			state, item = "DOMAIN_ORDER_STATE_COMPLETED", "DOMAIN_ORDER_ITEM_STATE_SUCCEEDED"
		}
		writeTestJSON(w, 200, `{"id":"`+testOrderID+`","state":"`+state+`","paymentMethodId":"pm-default","currency":"USD","total":"12.66",
			"items":[{"domainName":"example.com","kind":"DOMAIN_ORDER_ITEM_KIND_REGISTER","state":"`+item+`"}]}`)
	}
	f.handlers["POST /v1/registrar/orders/"+testOrderID+"/checkout"] = jsonReply(`{"state":"DOMAIN_ORDER_STATE_AUTHORIZED","order":{"id":"` + testOrderID + `","state":"DOMAIN_ORDER_STATE_AUTHORIZED"}}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		f.mu.Lock()
		f.requests = append(f.requests, key)
		if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut) {
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) == nil {
				f.bodies[key] = body
			}
		}
		h := f.handlers[key]
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s: missing token", key)
		}
		if h == nil {
			t.Errorf("unexpected request %s", key)
			writeTestJSON(w, 404, `{"code":5,"message":"not found"}`)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)

	client, err := api.NewClient(&api.Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	client.SetToken("tok")
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	e := &domainEnv{
		client: client, out: out, errOut: errOut, portal: "https://noderings.com",
		wait: domainWaitConfig{interval: time.Millisecond, maxInterval: 2 * time.Millisecond, timeout: 5 * time.Second},
	}
	return f, e, out, errOut
}

func (f *fakeRegistrar) body(key string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[key]
}

func (f *fakeRegistrar) called(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if r == key {
			return true
		}
	}
	return false
}

func jsonReply(body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { writeTestJSON(w, 200, body) }
}

func writeTestJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func registerItem(name string) (string, paidOptions) {
	return name, paidOptions{acceptTerms: "2026-12-01", mitConsent: true, yes: true}
}

func registerOrder(t *testing.T, e *domainEnv, name string, o paidOptions) error {
	t.Helper()
	item := orderInput(name, "DOMAIN_ORDER_ITEM_KIND_REGISTER", 1)
	return domainOrder(context.Background(), e, item, "contact-1", o)
}

func TestDomainRegisterHappyPath(t *testing.T) {
	t.Parallel()
	f, e, out, errOut := newFakeRegistrar(t)
	name, o := registerItem("Example.com.")

	if err := registerOrder(t, e, name, o); err != nil {
		t.Fatalf("register: %v\nstderr: %s", err, errOut)
	}
	create := f.body("POST /v1/registrar/orders")
	if create["idempotencyKey"] == "" || create["contactId"] != "contact-1" {
		t.Errorf("create body %v", create)
	}
	items, _ := create["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["domainName"] != "example.com" {
		t.Errorf("items %v", items)
	}
	checkout := f.body("POST /v1/registrar/orders/" + testOrderID + "/checkout")
	if checkout["paymentMethodId"] != "pm-default" || checkout["acceptTermsVersion"] != "2026-12-01" || checkout["mitConsent"] != true || checkout["idempotencyKey"] == "" {
		t.Errorf("checkout body %v", checkout)
	}
	if !strings.Contains(errOut.String(), "12.66 USD") {
		t.Errorf("quote not shown: %s", errOut)
	}
	if got := out.String(); !strings.Contains(got, "completed") || !strings.Contains(got, "example.com") || !strings.Contains(got, "succeeded") {
		t.Errorf("result: %s", got)
	}
	if strings.Contains(out.String(), "pm-default") || strings.Contains(errOut.String(), "pm-default") {
		t.Errorf("payment method id echoed: stdout %q stderr %q", out, errOut)
	}
}

func TestDomainRegisterUsesGivenCard(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	name, o := registerItem("example.com")
	o.card = "pm-other"
	if err := registerOrder(t, e, name, o); err != nil {
		t.Fatal(err)
	}
	if b := f.body("POST /v1/registrar/orders/" + testOrderID + "/price"); b["paymentMethodId"] != "pm-other" {
		t.Errorf("price body %v", b)
	}
	if b := f.body("POST /v1/registrar/orders/" + testOrderID + "/checkout"); b["paymentMethodId"] != "pm-other" {
		t.Errorf("checkout body %v", b)
	}
}

func TestDomainRegisterRequiresTermsAcceptance(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	name, o := registerItem("example.com")
	o.acceptTerms = ""
	err := registerOrder(t, e, name, o)
	if err == nil || !strings.Contains(err.Error(), "--accept-terms 2026-12-01") || !strings.Contains(err.Error(), "https://noderings.com/legal/domain-terms") {
		t.Fatalf("err = %v", err)
	}
	if ExitCode(err) != ExitMisuse {
		t.Errorf("exit code %d", ExitCode(err))
	}
	if f.called("POST /v1/registrar/orders/" + testOrderID + "/checkout") {
		t.Error("checked out without accepted terms")
	}

	// A stale version is rejected before checkout.
	o.acceptTerms = "2025-01-01"
	if err := registerOrder(t, e, name, o); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("stale terms: %v", err)
	}
}

func TestDomainRegisterRequiresMITConsent(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	name, o := registerItem("example.com")
	o.mitConsent = false
	err := registerOrder(t, e, name, o)
	if err == nil || !strings.Contains(err.Error(), "--mit-consent") {
		t.Fatalf("err = %v", err)
	}
	if f.called("POST /v1/registrar/orders/" + testOrderID + "/checkout") {
		t.Error("checked out without consent")
	}
}

func TestDomainRegisterPromptsWithoutYes(t *testing.T) {
	t.Parallel()
	_, e, _, _ := newFakeRegistrar(t)
	var questions []string
	e.confirm = func(q, _ string) (bool, error) {
		questions = append(questions, q)
		return true, nil
	}
	name, o := registerItem("example.com")
	o.yes, o.acceptTerms, o.mitConsent = false, "", false
	if err := registerOrder(t, e, name, o); err != nil {
		t.Fatal(err)
	}
	if len(questions) != 3 || !strings.Contains(questions[0], "version 2026-12-01") || !strings.Contains(questions[2], "12.66 USD") {
		t.Errorf("questions %q", questions)
	}

	// Declining the charge cancels before checkout.
	f2, e2, _, _ := newFakeRegistrar(t)
	e2.confirm = func(q, _ string) (bool, error) { return !strings.HasPrefix(q, "Charge"), nil }
	if err := registerOrder(t, e2, name, o); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("decline: %v", err)
	}
	if f2.called("POST /v1/registrar/orders/" + testOrderID + "/checkout") {
		t.Error("checked out after decline")
	}
}

func TestDomainRegisterPortalVerification(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	f.handlers["POST /v1/registrar/orders/"+testOrderID+"/checkout"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, 400, `{"code":9,"message":"This card needs verification. Finish the purchase in the portal: https://noderings.com/domains/checkout/x",
			"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"REQUIRES_PORTAL_VERIFICATION","domain":"api","metadata":{"portal_url":"https://noderings.com/domains/checkout/x"}}]}`)
	}
	name, o := registerItem("example.com")
	err := registerOrder(t, e, name, o)
	if err == nil || !strings.Contains(err.Error(), "3-D Secure") || !strings.Contains(err.Error(), "https://noderings.com/domains/checkout/x") {
		t.Fatalf("err = %v", err)
	}
}

func TestDomainRegisterRequiresAction(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	f.handlers["POST /v1/registrar/orders/"+testOrderID+"/checkout"] = jsonReply(`{"state":"DOMAIN_ORDER_STATE_AWAITING_PAYMENT","requiresAction":true,"paymentIntentId":"pi_1","clientSecret":"pi_1_secret"}`)
	name, o := registerItem("example.com")
	err := registerOrder(t, e, name, o)
	if err == nil || !strings.Contains(err.Error(), "3-D Secure") || !strings.Contains(err.Error(), "https://noderings.com/domains/checkout/"+testOrderID) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Error("client secret leaked into the message")
	}
}

func TestDomainRegisterNoCard(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	f.handlers["GET /v1/registrar/orders/"+testOrderID] = jsonReply(`{"id":"` + testOrderID + `","state":"DOMAIN_ORDER_STATE_QUOTED"}`)
	name, o := registerItem("example.com")
	err := registerOrder(t, e, name, o)
	if err == nil || !strings.Contains(err.Error(), "card only") || !strings.Contains(err.Error(), "/domains/checkout/"+testOrderID) {
		t.Fatalf("err = %v", err)
	}
}

func TestDomainRegisterCheckoutReasons(t *testing.T) {
	t.Parallel()
	for reason, want := range map[string]string{
		"CARD_DECLINED":    "declined",
		"QUOTE_EXPIRED":    "quote expired",
		"CONTACT_REQUIRED": "--contact",
		"NAME_UNAVAILABLE": "example.com is no longer available",
	} {
		f, e, _, _ := newFakeRegistrar(t)
		f.handlers["POST /v1/registrar/orders/"+testOrderID+"/checkout"] = func(w http.ResponseWriter, _ *http.Request) {
			writeTestJSON(w, 400, `{"code":9,"message":"x","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"`+reason+`","metadata":{"domain":"example.com"}}]}`)
		}
		name, o := registerItem("example.com")
		if err := registerOrder(t, e, name, o); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", reason, err, want)
		}
	}
}

func TestDomainRegisterFailedOrder(t *testing.T) {
	t.Parallel()
	f, e, out, _ := newFakeRegistrar(t)
	f.handlers["GET /v1/registrar/orders/"+testOrderID] = jsonReply(`{"id":"` + testOrderID + `","state":"DOMAIN_ORDER_STATE_FAILED","paymentMethodId":"pm-default",
		"items":[{"domainName":"example.com","kind":"DOMAIN_ORDER_ITEM_KIND_REGISTER","state":"DOMAIN_ORDER_ITEM_STATE_FAILED","failureMessage":"The registry rejected the name."}]}`)
	name, o := registerItem("example.com")
	err := registerOrder(t, e, name, o)
	if err == nil || !strings.Contains(err.Error(), "nothing was charged") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out.String(), "The registry rejected the name.") {
		t.Errorf("out %s", out)
	}
}

func TestDomainRegisterJSON(t *testing.T) {
	t.Parallel()
	_, e, out, _ := newFakeRegistrar(t)
	e.json = true
	name, o := registerItem("example.com")
	if err := registerOrder(t, e, name, o); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got["state"] != "DOMAIN_ORDER_STATE_COMPLETED" {
		t.Fatalf("json %s: %v", out, err)
	}
	if _, ok := got["paymentMethodId"]; ok || strings.Contains(out.String(), "pm-default") {
		t.Fatalf("payment method id leaked into json: %s", out)
	}
}

func TestWaitForDomainOrderTimeout(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	f.handlers["GET /v1/registrar/orders/"+testOrderID] = jsonReply(`{"id":"` + testOrderID + `","state":"DOMAIN_ORDER_STATE_PROCESSING"}`)
	e.wait.timeout = 100 * time.Millisecond
	last, err := waitForDomainOrder(context.Background(), e, testOrderID)
	if err == nil || !strings.Contains(err.Error(), "still") || last == nil || deref(last.State) != "DOMAIN_ORDER_STATE_PROCESSING" {
		t.Fatalf("%v %v", last, err)
	}
}

func TestDomainTransfer(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	f.handlers["POST /v1/registrar/transfer-check"] = jsonReply(`{"results":[{"name":"example.com","transferable":true,"authCodeRequired":true,"warnings":["Unlock the domain first."]}]}`)
	item := orderInput("example.com", "DOMAIN_ORDER_ITEM_KIND_TRANSFER_IN", 0)
	_, o := registerItem("example.com")
	if err := domainTransfer(context.Background(), e, item, "", false, "", o); err == nil || !strings.Contains(err.Error(), "auth code") {
		t.Fatalf("missing auth code: %v", err)
	}
	if err := domainTransfer(context.Background(), e, item, "AbC-123", true, "", o); err != nil {
		t.Fatal(err)
	}
	items, _ := f.body("POST /v1/registrar/orders")["items"].([]any)
	it := items[0].(map[string]any)
	if it["kind"] != "DOMAIN_ORDER_ITEM_KIND_TRANSFER_IN" || it["authCode"] != "AbC-123" || it["importNameserversFromRegistry"] != true {
		t.Errorf("item %v", it)
	}

	f.handlers["POST /v1/registrar/transfer-check"] = jsonReply(`{"results":[{"name":"example.com","transferable":false,"reason":"Registered less than 60 days ago."}]}`)
	if err := domainTransfer(context.Background(), e, item, "x", false, "", o); err == nil || !strings.Contains(err.Error(), "60 days") {
		t.Fatalf("not transferable: %v", err)
	}
}

func TestDomainRenew(t *testing.T) {
	t.Parallel()
	f, e, _, _ := newFakeRegistrar(t)
	f.handlers["POST /v1/registrar/domains/example.com/renew"] = jsonReply(`{"id":"` + testOrderID + `","state":"DOMAIN_ORDER_STATE_QUOTED"}`)
	_, o := registerItem("example.com")
	if err := domainRenew(context.Background(), e, "example.com", 2, o); err != nil {
		t.Fatal(err)
	}
	b := f.body("POST /v1/registrar/domains/example.com/renew")
	if b["years"] != float64(2) || b["idempotencyKey"] == "" {
		t.Errorf("renew body %v", b)
	}
	if !f.called("POST /v1/registrar/orders/" + testOrderID + "/checkout") {
		t.Error("renew order not checked out")
	}
}

func TestDomainSearchAndListOutput(t *testing.T) {
	t.Parallel()
	f, e, out, _ := newFakeRegistrar(t)
	f.handlers["POST /v1/registrar/search"] = jsonReply(`{"results":[
		{"name":"evergreen.com","availability":"DOMAIN_AVAILABILITY_AVAILABLE","currency":"USD","firstYearPrice":"10.46","renewalPrice":"12.00","exactMatch":true},
		{"name":"evergreen.io","availability":"DOMAIN_AVAILABILITY_TAKEN","reason":"Already registered."}]}`)
	if err := domainSearch(context.Background(), e, "evergreen", []string{".com", "io"}, false); err != nil {
		t.Fatal(err)
	}
	if tlds, _ := f.body("POST /v1/registrar/search")["tlds"].([]any); len(tlds) != 2 || tlds[0] != "com" {
		t.Errorf("tlds %v", tlds)
	}
	got := out.String()
	for _, want := range []string{"NAME", "evergreen.com", "available", "10.46 USD", "taken", "Already registered.", "Prices exclude tax."} {
		if !strings.Contains(got, want) {
			t.Errorf("search output lacks %q:\n%s", want, got)
		}
	}

	out.Reset()
	f.handlers["GET /v1/registrar/domains"] = jsonReply(`{"domains":[{"name":"example.com","state":"REGISTERED_DOMAIN_STATE_ACTIVE","holds":["DOMAIN_HOLD_VERIFICATION"],
		"expiresAt":"2027-12-03T10:00:00Z","autoRenew":true,"transferLock":true,"nsMode":"DOMAIN_NS_MODE_NODERINGS"}],"totalCount":3}`)
	if err := domainList(context.Background(), e, listParams()); err != nil {
		t.Fatal(err)
	}
	got = out.String()
	for _, want := range []string{"example.com", "active (hold: verification)", "2027-12-03", "NodeRings", "Showing 1 of 3"} {
		if !strings.Contains(got, want) {
			t.Errorf("list output lacks %q:\n%s", want, got)
		}
	}

	out.Reset()
	e.json = true
	if err := domainList(context.Background(), e, listParams()); err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil || parsed["domains"] == nil {
		t.Fatalf("json %s: %v", out, err)
	}
}

func TestDomainAuthCodeWithoutReauth(t *testing.T) {
	t.Parallel()
	f, e, out, _ := newFakeRegistrar(t)
	err := domainAuthCode(context.Background(), e, "example.com", "")
	if err == nil || !strings.Contains(err.Error(), "https://noderings.com/organization/domains/example.com") || !strings.Contains(err.Error(), "--reauth-token") {
		t.Fatalf("err = %v", err)
	}
	if f.called("POST /v1/registrar/domains/example.com/auth-code") || out.Len() != 0 {
		t.Error("auth code requested without a step-up token")
	}

	// With a token the code is printed; an expired token points to the portal.
	f.handlers["POST /v1/registrar/domains/example.com/auth-code"] = jsonReply(`{"authCode":"s3cr3t"}`)
	if err := domainAuthCode(context.Background(), e, "example.com", "rt"); err != nil || strings.TrimSpace(out.String()) != "s3cr3t" {
		t.Fatalf("%v %q", err, out)
	}
	if b := f.body("POST /v1/registrar/domains/example.com/auth-code"); b["reauthToken"] != "rt" {
		t.Errorf("body %v", b)
	}
	f.handlers["POST /v1/registrar/domains/example.com/auth-code"] = func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, 400, `{"code":9,"message":"x","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"REAUTH_REQUIRED"}]}`)
	}
	if err := domainAuthCode(context.Background(), e, "example.com", "old"); err == nil || !strings.Contains(err.Error(), "/organization/domains/example.com") {
		t.Fatalf("expired token: %v", err)
	}
}

func TestDomainSettings(t *testing.T) {
	t.Parallel()
	f, e, out, _ := newFakeRegistrar(t)
	ok := jsonReply(`{"name":"example.com"}`)
	f.handlers["PUT /v1/registrar/domains/example.com/nameservers"] = ok
	f.handlers["PUT /v1/registrar/domains/example.com/auto-renew"] = ok
	f.handlers["PUT /v1/registrar/domains/example.com/lock"] = ok
	f.handlers["PUT /v1/registrar/domains/example.com/dnssec"] = ok
	ctx := context.Background()

	if err := domainSetNameservers(ctx, e, "example.com", []string{"ns1.example.net"}, false); err == nil {
		t.Error("one nameserver accepted")
	}
	if err := domainSetNameservers(ctx, e, "example.com", []string{"ns1.example.net", "ns2.example.net"}, false); err != nil {
		t.Fatal(err)
	}
	if b := f.body("PUT /v1/registrar/domains/example.com/nameservers"); b["nsMode"] != "DOMAIN_NS_MODE_CUSTOM" {
		t.Errorf("ns body %v", b)
	}

	if err := domainAutoRenew(ctx, e, "example.com", true, "", false, true); err == nil || !strings.Contains(err.Error(), "--mit-consent") {
		t.Errorf("auto-renew without consent: %v", err)
	}
	if err := domainAutoRenew(ctx, e, "example.com", true, "pm-1", true, true); err != nil {
		t.Fatal(err)
	}
	if b := f.body("PUT /v1/registrar/domains/example.com/auto-renew"); b["autoRenew"] != true || b["mitConsent"] != true || b["paymentMethodId"] != "pm-1" {
		t.Errorf("auto-renew body %v", b)
	}

	if err := domainLock(ctx, e, "example.com", false, ""); err == nil || !strings.Contains(err.Error(), "portal") {
		t.Errorf("unlock without reauth: %v", err)
	}
	if err := domainLock(ctx, e, "example.com", true, ""); err != nil {
		t.Fatal(err)
	}

	if err := domainDnssec(ctx, e, "example.com", "custom", []string{"12345:13:2:abcdef"}); err != nil {
		t.Fatal(err)
	}
	ds, _ := f.body("PUT /v1/registrar/domains/example.com/dnssec")["dsRecords"].([]any)
	if len(ds) != 1 || ds[0].(map[string]any)["keyTag"] != float64(12345) || ds[0].(map[string]any)["digest"] != "ABCDEF" {
		t.Errorf("ds %v", ds)
	}
	if err := domainDnssec(ctx, e, "example.com", "custom", []string{"bad"}); err == nil {
		t.Error("bad DS accepted")
	}
	if !strings.Contains(out.String(), "Transfer lock on for example.com.") {
		t.Errorf("out %s", out)
	}
}

func orderInput(name, kind string, years int32) generated.V1DomainOrderItemInput {
	name = normalizeDomainName(name)
	k := generated.V1DomainOrderItemKind(kind)
	in := generated.V1DomainOrderItemInput{Kind: &k, DomainName: &name, AutoRenew: optBoolAlways(true)}
	if years > 0 {
		in.Years = &years
	}
	return in
}

func listParams() generated.RegisteredDomainServiceListRegisteredDomainsParams {
	return generated.RegisteredDomainServiceListRegisteredDomainsParams{}
}

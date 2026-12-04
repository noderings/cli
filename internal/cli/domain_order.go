package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"github.com/noderings/cli/internal/api"
	generated "github.com/noderings/cli/internal/api/generated"
)

// domainAPIRetries bounds retries of registrar API calls. Creates and the
// checkout carry an idempotency key, so a retried request never charges twice.
const domainAPIRetries = 3

// domainEnv is what the domain commands need; tests build it directly.
type domainEnv struct {
	client *api.Client
	out    io.Writer // results (tables or JSON)
	errOut io.Writer // progress and hints
	json   bool
	// portal is the console base URL (frontend.base_url), for links.
	portal string
	// confirm asks a yes/no question; nil means the question cannot be asked.
	confirm func(question, hint string) (bool, error)
	wait    domainWaitConfig
}

type domainWaitConfig struct {
	interval, maxInterval, timeout time.Duration
}

func defaultDomainWait() domainWaitConfig {
	return domainWaitConfig{interval: 2 * time.Second, maxInterval: 15 * time.Second, timeout: 10 * time.Minute}
}

func (e *domainEnv) checkoutURL(orderID string) string {
	return strings.TrimRight(e.portal, "/") + "/domains/checkout/" + orderID
}

func (e *domainEnv) domainURL(name string) string {
	return strings.TrimRight(e.portal, "/") + "/organization/domains/" + name
}

// domainCall runs one registrar API call and decodes its JSON response.
func domainCall[T any](ctx context.Context, e *domainEnv, op string, fn func(c *generated.Client) (*http.Response, error)) (*T, error) {
	gen := e.client.GetGeneratedClient()
	resp, err := e.client.DoWithAutoRefresh(ctx, domainAPIRetries, func() (*http.Response, error) {
		return fn(gen)
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%s: %w", op, api.ParseError(resp))
	}
	body, err := readLimitedJSON(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%s: read response: %w", op, err)
	}
	out := new(T)
	if len(strings.TrimSpace(string(body))) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return nil, fmt.Errorf("%s: decode response: %w", op, err)
	}
	return out, nil
}

// paidOptions are the purchase choices shared by register, transfer and renew.
type paidOptions struct {
	card        string // payment method ID; empty = the organization's default card
	acceptTerms string // terms version the caller accepts; never implied
	mitConsent  bool   // consent to automatic renewal charges
	yes         bool   // skip confirmation prompts
	noWait      bool
}

// orderFinal reports whether a domain order state will not change any more.
func orderFinal(s generated.V1DomainOrderState) bool {
	switch s {
	case generated.DOMAINORDERSTATECOMPLETED, generated.DOMAINORDERSTATEPARTIALLYCOMPLETED,
		generated.DOMAINORDERSTATEFAILED, generated.DOMAINORDERSTATECANCELED, generated.DOMAINORDERSTATEEXPIRED:
		return true
	}
	return false
}

// payDomainOrder quotes an order, asks for the explicit acceptances, checks it
// out with a card, and waits for the result. Domains are paid by card only.
func payDomainOrder(ctx context.Context, e *domainEnv, order *generated.V1DomainOrder, o paidOptions) error {
	orderID := deref(order.Id)
	if orderID == "" {
		return errors.New("the API returned an order without an ID")
	}
	priceBody := generated.DomainOrderServicePriceDomainOrderJSONRequestBody{}
	if o.card != "" {
		priceBody.PaymentMethodId = &o.card
	}
	quote, err := domainCall[generated.V1DomainOrderQuote](ctx, e, "price domain order", func(c *generated.Client) (*http.Response, error) {
		return c.DomainOrderServicePriceDomainOrder(ctx, orderID, priceBody)
	})
	if err != nil {
		return explainDomainOrderError(e, orderID, err)
	}
	printQuote(e.errOut, quote)

	if deref(quote.TaxRequiresAddress) {
		return fmt.Errorf("a billing address is needed to calculate tax. Add it and finish the purchase in the portal: %s", e.checkoutURL(orderID))
	}
	if deref(quote.BillingCountryConfirmationRequired) {
		return fmt.Errorf("your billing country matches neither the card nor your location and must be confirmed. Finish the purchase in the portal: %s", e.checkoutURL(orderID))
	}
	for _, l := range derefSlice(quote.Lines) {
		if l.Available != nil && !*l.Available {
			return fmt.Errorf("%s is not available: %s", deref(l.DomainName), orDash(deref(l.UnavailableReason)))
		}
	}

	terms, err := acceptTermsVersion(e, quote, o)
	if err != nil {
		return err
	}
	mit, err := mitConsent(e, quote, o)
	if err != nil {
		return err
	}

	// PriceDomainOrder picks the default card when none was named.
	current, err := domainCall[generated.V1DomainOrder](ctx, e, "get domain order", func(c *generated.Client) (*http.Response, error) {
		return c.DomainOrderServiceGetDomainOrder(ctx, orderID)
	})
	if err != nil {
		return err
	}
	card := o.card
	if card == "" {
		card = deref(current.PaymentMethodId)
	}
	if card == "" {
		return fmt.Errorf("no card on file. Domains are paid by card only (account credit and coupons do not apply). Add a card and finish the purchase in the portal: %s", e.checkoutURL(orderID))
	}

	if !o.yes {
		q := fmt.Sprintf("Charge %s %s to the card for this order?", orDash(deref(quote.Total)), deref(quote.Currency))
		if err := askOrCancel(e, q, "re-run with --yes to skip confirmation"); err != nil {
			return err
		}
	}

	key := uuid.NewString()
	body := generated.DomainOrderServiceCheckoutDomainOrderJSONRequestBody{
		PaymentMethodId:    &card,
		IdempotencyKey:     &key,
		AcceptTermsVersion: &terms,
		MitConsent:         &mit,
	}
	res, err := domainCall[generated.V1CheckoutDomainOrderResponse](ctx, e, "checkout domain order", func(c *generated.Client) (*http.Response, error) {
		return c.DomainOrderServiceCheckoutDomainOrder(ctx, orderID, body)
	})
	if err != nil {
		return explainDomainOrderError(e, orderID, err)
	}
	if deref(res.RequiresAction) {
		// A signed-in user's card asked for 3-D Secure. The CLI cannot show the
		// bank's challenge; the portal checkout page resumes this order.
		return fmt.Errorf("your card needs 3-D Secure verification, which only works in a browser. The card is not charged yet. Finish the purchase in the portal: %s", e.checkoutURL(orderID))
	}

	final := res.Order
	if res.State != nil && deref(res.State) == generated.DOMAINORDERSTATEINREVIEW {
		outln(e.errOut, "The order is in a short manual review. Your card is authorized, not charged; you get an email when it continues.")
	}
	if !o.noWait {
		outln(e.errOut, "Waiting for the registry...")
		final, err = waitForDomainOrder(ctx, e, orderID)
		if err != nil {
			if final != nil {
				_ = printOrderResult(e, final)
			}
			return fmt.Errorf("%w. Check later with: nr domain order %s", err, orderID)
		}
	}
	if final == nil {
		final = current
	}
	if err := printOrderResult(e, final); err != nil {
		return err
	}
	return orderOutcomeError(final)
}

// waitForDomainOrder polls GetDomainOrder with backoff until the order is final.
func waitForDomainOrder(ctx context.Context, e *domainEnv, orderID string) (*generated.V1DomainOrder, error) {
	w := e.wait
	if w.interval <= 0 {
		w = defaultDomainWait()
	}
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	interval := w.interval
	var last *generated.V1DomainOrder
	for {
		order, err := domainCall[generated.V1DomainOrder](ctx, e, "get domain order", func(c *generated.Client) (*http.Response, error) {
			return c.DomainOrderServiceGetDomainOrder(ctx, orderID)
		})
		if err != nil {
			if ctx.Err() != nil {
				return last, fmt.Errorf("the order is still being processed after %s (some registries take longer)", w.timeout)
			}
			return last, err
		}
		last = order
		if orderFinal(deref(order.State)) {
			return order, nil
		}
		select {
		case <-ctx.Done():
			return last, fmt.Errorf("the order is still %s after %s (some registries take longer)", stateLabel(string(deref(order.State)), "DOMAIN_ORDER_STATE_"), w.timeout)
		case <-time.After(interval):
		}
		interval = min(interval+interval/2, w.maxInterval)
	}
}

// acceptTermsVersion returns the terms version to send at checkout. Acceptance
// is never implied: it comes from --accept-terms or an answered prompt.
func acceptTermsVersion(e *domainEnv, quote *generated.V1DomainOrderQuote, o paidOptions) (string, error) {
	current := deref(quote.TermsVersion)
	link := absoluteURL(e.portal, deref(quote.TermsUrl))
	if o.acceptTerms != "" {
		if current != "" && o.acceptTerms != current {
			return "", fmt.Errorf("--accept-terms %s does not match the current domain terms version %s; read %s and pass --accept-terms %s", o.acceptTerms, current, link, current)
		}
		return o.acceptTerms, nil
	}
	if o.yes || e.confirm == nil {
		return "", UsageErrorf("accepting the domain registration terms is required: read %s and pass --accept-terms %s", link, current)
	}
	ok, err := e.confirm(fmt.Sprintf("Do you accept the NodeRings Domain Registration Terms (version %s, %s), the registrar's Registration Agreement and the Registrant Benefits and Responsibilities?", current, link),
		"pass --accept-terms "+current)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("canceled: the terms were not accepted")
	}
	return current, nil
}

// mitConsent returns the consent to automatic renewal charges, which is needed
// when an item renews automatically.
func mitConsent(e *domainEnv, quote *generated.V1DomainOrderQuote, o paidOptions) (bool, error) {
	if o.mitConsent || !deref(quote.MitConsentRequired) {
		return o.mitConsent, nil
	}
	text := deref(quote.MitConsentText)
	if text == "" {
		text = "Charge this card automatically to renew these domains before they expire. I can turn this off any time."
	}
	if o.yes || e.confirm == nil {
		return false, UsageErrorf("auto-renew needs your consent to automatic card charges (%q): pass --mit-consent, or --no-auto-renew", text)
	}
	ok, err := e.confirm(text, "pass --mit-consent or --no-auto-renew")
	if err != nil {
		return false, err
	}
	if !ok {
		return false, errors.New("canceled: without consent to automatic renewal charges, re-run with --no-auto-renew")
	}
	return true, nil
}

func askOrCancel(e *domainEnv, question, hint string) error {
	if e.confirm == nil {
		return UsageErrorf("confirmation required: %s", hint)
	}
	ok, err := e.confirm(question, hint)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("canceled")
	}
	return nil
}

// explainDomainOrderError turns checkout error reasons into next steps.
func explainDomainOrderError(e *domainEnv, orderID string, err error) error {
	link := e.checkoutURL(orderID)
	switch api.ErrorReason(err) {
	case "REQUIRES_PORTAL_VERIFICATION":
		if u := api.ErrorMetadata(err, "portal_url"); u != "" {
			link = u
		}
		return fmt.Errorf("your card needs 3-D Secure verification, which only works in a browser; API tokens cannot complete it. Nothing was charged. Finish the purchase in the portal: %s", link)
	case "CARD_DECLINED":
		return fmt.Errorf("the card was declined; nothing was charged. Try another card with --card, or add one in the portal: %s", link)
	case "QUOTE_EXPIRED":
		return errors.New("the price quote expired; run the command again for a new quote")
	case "PRICE_CHANGED":
		return errors.New("a price changed since the quote; run the command again to review the new price")
	case "NAME_UNAVAILABLE":
		name := api.ErrorMetadata(err, "domain")
		if name == "" {
			name = "a domain in the order"
		}
		return fmt.Errorf("%s is no longer available; nothing was charged", name)
	case "BILLING_ADDRESS_REQUIRED":
		return fmt.Errorf("a billing address is needed to calculate tax. Add it and finish the purchase in the portal: %s", link)
	case "EVIDENCE_CONFIRMATION_REQUIRED":
		return fmt.Errorf("your billing country matches neither the card nor your location and must be confirmed. Finish the purchase in the portal: %s", link)
	case "TERMS_NOT_ACCEPTED":
		return errors.New("the domain registration terms changed; run the command again and accept the current version with --accept-terms")
	case "MIT_CONSENT_REQUIRED":
		return errors.New("auto-renew needs your consent to automatic card charges: pass --mit-consent, or --no-auto-renew")
	case "CONTACT_REQUIRED":
		return errors.New("a registrant contact is required: pass --contact <id> (see nr domain contacts list) or create one in the portal")
	case "EMAIL_NOT_VERIFIED":
		return errors.New("verify your account email address before buying a domain")
	case "PURCHASE_BLOCKED":
		return fmt.Errorf("domain purchases are blocked for this organization; contact support (%w)", err)
	case "REGISTRAR_UNAVAILABLE":
		return errors.New("domain registration is temporarily unavailable; nothing was charged. Try again later")
	}
	return err
}

func orderOutcomeError(o *generated.V1DomainOrder) error {
	switch deref(o.State) {
	case generated.DOMAINORDERSTATECOMPLETED:
		return nil
	case generated.DOMAINORDERSTATEPARTIALLYCOMPLETED:
		return errors.New("the order completed only partly; failed items were not charged")
	case generated.DOMAINORDERSTATEFAILED:
		msg := deref(o.FailureMessage)
		if msg == "" {
			msg = "see the items above"
		}
		return fmt.Errorf("the order failed and nothing was charged: %s", msg)
	case generated.DOMAINORDERSTATECANCELED, generated.DOMAINORDERSTATEEXPIRED:
		return fmt.Errorf("the order was %s; nothing was charged", stateLabel(string(deref(o.State)), "DOMAIN_ORDER_STATE_"))
	}
	return nil
}

func printQuote(w io.Writer, q *generated.V1DomainOrderQuote) {
	cur := deref(q.Currency)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	outln(tw, "DOMAIN\tOPERATION\tYEARS\tPRICE\tRENEWS AT")
	for _, l := range derefSlice(q.Lines) {
		outf(tw, "%s\t%s\t%d\t%s %s\t%s\n", deref(l.DomainName), stateLabel(string(deref(l.Kind)), "DOMAIN_ORDER_ITEM_KIND_"),
			deref(l.Years), orDash(deref(l.Subtotal)), cur, orDash(deref(l.RenewalPrice)))
	}
	_ = tw.Flush()
	outf(w, "Subtotal %s %s, tax %s %s, total %s %s\n", orDash(deref(q.Subtotal)), cur, orDash(deref(q.TaxAmount)), cur, orDash(deref(q.Total)), cur)
}

func printOrderResult(e *domainEnv, o *generated.V1DomainOrder) error {
	if e.json {
		// The order carries the card id the quote selected. It is used to
		// check out and is not part of the command output.
		sanitized := *o
		sanitized.PaymentMethodId = nil
		return writeJSONTo(e.out, &sanitized)
	}
	outf(e.out, "Order %s: %s\n", deref(o.Id), stateLabel(string(deref(o.State)), "DOMAIN_ORDER_STATE_"))
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	outln(tw, "DOMAIN\tOPERATION\tRESULT\tDETAIL")
	for _, it := range derefSlice(o.Items) {
		detail := deref(it.FailureMessage)
		if detail == "" && deref(it.State) == generated.DOMAINORDERITEMSTATESUBMITTED {
			detail = "the registry is still processing it"
		}
		outf(tw, "%s\t%s\t%s\t%s\n", deref(it.DomainName), stateLabel(string(deref(it.Kind)), "DOMAIN_ORDER_ITEM_KIND_"),
			stateLabel(string(deref(it.State)), "DOMAIN_ORDER_ITEM_STATE_"), orDash(detail))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if t := deref(o.Total); t != "" {
		outf(e.out, "Total %s %s\n", t, deref(o.Currency))
	}
	return nil
}

// stateLabel turns DOMAIN_ORDER_STATE_PARTIALLY_COMPLETED into "partially completed".
func stateLabel(v, prefix string) string {
	v = strings.TrimPrefix(v, prefix)
	if v == "" || strings.HasSuffix(v, "UNSPECIFIED") {
		return "-"
	}
	return strings.ToLower(strings.ReplaceAll(v, "_", " "))
}

func absoluteURL(base, ref string) string {
	if ref == "" {
		return strings.TrimRight(base, "/") + "/legal/domain-terms"
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		return ref
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(ref, "/")
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func derefSlice[T any](p *[]T) []T {
	if p == nil {
		return nil
	}
	return *p
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// outf and outln write command output; a failed write to stdout or stderr is
// not actionable here.
func outf(w io.Writer, format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }

func outln(w io.Writer, a ...any) { _, _ = fmt.Fprintln(w, a...) }

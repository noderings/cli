package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/noderings/cli/internal/api"
	generated "github.com/noderings/cli/internal/api/generated"
	"github.com/noderings/cli/internal/config"
)

var domainCmd = &cobra.Command{
	Use:   "domain",
	Short: "Search, register and manage domain names",
	Long: `Search, register, transfer and manage domain names registered through NodeRings.

Domains are paid by card only (account credit and coupons do not apply). Paid
commands (register, transfer, renew) show the price and ask for confirmation;
--yes skips the prompts but then the terms version (--accept-terms) and, when
auto-renew is on, --mit-consent must be passed explicitly. A card that asks
for 3-D Secure cannot be confirmed from the CLI: the command prints a portal
link where the purchase can be finished.`,
}

func init() {

	search := &cobra.Command{
		Use:   "search <query>",
		Short: "Search for available domain names",
		Args:  cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			tlds, _ := cmd.Flags().GetStringSlice("tld")
			suggestions, _ := cmd.Flags().GetBool("suggestions")
			return domainSearch(ctx, e, args[0], tlds, suggestions)
		}),
	}
	search.Flags().StringSlice("tld", nil, "Only these TLDs (comma-separated, without dot)")
	search.Flags().Bool("suggestions", false, "Include name suggestions")

	check := &cobra.Command{
		Use:   "check <name>...",
		Short: "Check live availability and price of domain names",
		Args:  cobra.RangeArgs(1, 25),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, _ *cobra.Command, args []string) error {
			return domainCheck(ctx, e, args)
		}),
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "List the organization's domains",
		Args:  cobra.NoArgs,
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, _ []string) error {
			search, _ := cmd.Flags().GetString("search")
			expiring, _ := cmd.Flags().GetBool("expiring-soon")
			attention, _ := cmd.Flags().GetBool("needs-attention")
			page, _ := cmd.Flags().GetInt32("page")
			size, _ := cmd.Flags().GetInt32("page-size")
			return domainList(ctx, e, generated.RegisteredDomainServiceListRegisteredDomainsParams{
				Search: optString(search), ExpiringSoon: optBool(expiring), NeedsAttention: optBool(attention),
				Page: &page, PageSize: &size,
			})
		}),
	}
	list.Flags().String("search", "", "Only names containing this text")
	list.Flags().Bool("expiring-soon", false, "Only domains to renew within 30 days")
	list.Flags().Bool("needs-attention", false, "Only domains with a hold, pending verification, failed renewal or outgoing transfer")
	list.Flags().Int32("page", 0, "Page number (0-indexed)")
	list.Flags().Int32("page-size", 50, "Items per page (max 100)")

	get := &cobra.Command{
		Use:   "get <name>",
		Short: "Show a domain",
		Args:  cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, _ *cobra.Command, args []string) error {
			return domainGet(ctx, e, args[0])
		}),
	}

	order := &cobra.Command{
		Use:   "order <order-id>",
		Short: "Show a domain order and the result of each item",
		Args:  cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, _ *cobra.Command, args []string) error {
			o, err := domainCall[generated.V1DomainOrder](ctx, e, "get domain order", func(c *generated.Client) (*http.Response, error) {
				return c.DomainOrderServiceGetDomainOrder(ctx, args[0])
			})
			if err != nil {
				return err
			}
			return printOrderResult(e, o)
		}),
	}

	register := &cobra.Command{
		Use:   "register <name>",
		Short: "Register a domain name (paid by card)",
		Long: `Register a domain name. Creates an order, shows the price with tax, and after
confirmation charges the given card (--card) or the organization's default
card, then waits until the registry confirms.

Example:
  nr domain register example.com --years 2 --contact <contact-id> --accept-terms 2026-12-01 --mit-consent --yes`,
		Args: cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			in, o, err := orderItemFromFlags(cmd, args[0], generated.DOMAINORDERITEMKINDREGISTER)
			if err != nil {
				return err
			}
			return domainOrder(ctx, e, in, contactFlag(cmd), o)
		}),
	}
	addOrderItemFlags(register)

	transfer := &cobra.Command{
		Use:   "transfer <name>",
		Short: "Transfer a domain name to NodeRings (paid by card)",
		Long: `Transfer a domain from another registrar. Unlock it at the current registrar
and get its auth code first. The auth code is read from --auth-code, the
NR_DOMAIN_AUTH_CODE environment variable, or a prompt.`,
		Args: cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			in, o, err := orderItemFromFlags(cmd, args[0], generated.DOMAINORDERITEMKINDTRANSFERIN)
			if err != nil {
				return err
			}
			code, _ := cmd.Flags().GetString("auth-code")
			if code == "" {
				code = strings.TrimSpace(os.Getenv("NR_DOMAIN_AUTH_CODE"))
			}
			keep, _ := cmd.Flags().GetBool("keep-nameservers")
			return domainTransfer(ctx, e, in, code, keep, contactFlag(cmd), o)
		}),
	}
	addOrderItemFlags(transfer)
	transfer.Flags().String("auth-code", "", "Transfer auth code from the current registrar (or NR_DOMAIN_AUTH_CODE)")
	transfer.Flags().Bool("keep-nameservers", false, "Keep the nameservers the domain uses now")

	renew := &cobra.Command{
		Use:   "renew <name>",
		Short: "Renew a domain now (paid by card)",
		Args:  cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			years, _ := cmd.Flags().GetInt32("years")
			return domainRenew(ctx, e, args[0], years, paidFlags(cmd))
		}),
	}
	renew.Flags().Int32("years", 1, "Years to add (1-10)")
	addPaidFlags(renew)

	nameservers := &cobra.Command{Use: "nameservers", Short: "Manage a domain's nameservers"}
	nsSet := &cobra.Command{
		Use:   "set <name> [nameserver...]",
		Short: "Use NodeRings DNS (--noderings) or 2-13 custom nameservers",
		Args:  cobra.MinimumNArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			nr, _ := cmd.Flags().GetBool("noderings")
			return domainSetNameservers(ctx, e, args[0], args[1:], nr)
		}),
	}
	nsSet.Flags().Bool("noderings", false, "Use NodeRings DNS (ans1/ans2.nrings.io)")
	nameservers.AddCommand(nsSet)

	autorenew := &cobra.Command{Use: "autorenew", Short: "Turn automatic renewal on or off"}
	arOn := &cobra.Command{
		Use:   "on <name>",
		Short: "Renew automatically before expiry, charged to a card",
		Args:  cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			card, _ := cmd.Flags().GetString("card")
			consent, _ := cmd.Flags().GetBool("mit-consent")
			yes, _ := cmd.Flags().GetBool("yes")
			return domainAutoRenew(ctx, e, args[0], true, card, consent, yes)
		}),
	}
	arOn.Flags().String("card", "", "Card (payment method ID) for renewals; default: the organization's default card")
	arOn.Flags().Bool("mit-consent", false, "Consent to automatic renewal charges to the card")
	arOn.Flags().Bool("yes", false, "Do not ask for consent; requires --mit-consent")
	arOff := &cobra.Command{
		Use:   "off <name>",
		Short: "Stop automatic renewal",
		Args:  cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, _ *cobra.Command, args []string) error {
			return domainAutoRenew(ctx, e, args[0], false, "", false, true)
		}),
	}
	autorenew.AddCommand(arOn, arOff)

	lock := &cobra.Command{Use: "lock", Short: "Turn the registrar transfer lock on or off"}
	lockOn := &cobra.Command{
		Use:   "on <name>",
		Short: "Lock the domain against transfers",
		Args:  cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, _ *cobra.Command, args []string) error {
			return domainLock(ctx, e, args[0], true, "")
		}),
	}
	lockOff := &cobra.Command{
		Use:   "off <name>",
		Short: "Unlock the domain for a transfer (needs re-authentication)",
		Args:  cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			return domainLock(ctx, e, args[0], false, reauthToken(cmd))
		}),
	}
	addReauthFlag(lockOff)
	lock.AddCommand(lockOn, lockOff)

	dnssec := &cobra.Command{
		Use:   "dnssec <name> <managed|off|custom>",
		Short: "Set DNSSEC: managed (NodeRings DNS), off, or custom DS records",
		Long: `Set DNSSEC for a domain.
  managed  NodeRings signs the zone and publishes the keys (NodeRings DNS only)
  off      remove DNSSEC at the registry
  custom   publish your own DS records (custom nameservers):
           --ds <key-tag>:<algorithm>:<digest-type>:<digest> (repeatable)`,
		Args: cobra.ExactArgs(2),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			ds, _ := cmd.Flags().GetStringArray("ds")
			return domainDnssec(ctx, e, args[0], args[1], ds)
		}),
	}
	dnssec.Flags().StringArray("ds", nil, "DS record key-tag:algorithm:digest-type:digest (custom mode, repeatable)")

	authCode := &cobra.Command{
		Use:   "auth-code <name>",
		Short: "Show the transfer auth code (needs re-authentication)",
		Long: `Show the domain's transfer auth code. This needs a fresh re-authentication
(password and/or two-factor code). The CLI does not ask for your password;
pass a step-up token from the API (--reauth-token or NR_REAUTH_TOKEN), or
open the printed portal link. Service accounts cannot read auth codes.`,
		Args: cobra.ExactArgs(1),
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error {
			return domainAuthCode(ctx, e, args[0], reauthToken(cmd))
		}),
	}
	addReauthFlag(authCode)

	contacts := &cobra.Command{Use: "contacts", Short: "Registrant contacts"}
	contactsList := &cobra.Command{
		Use:   "list",
		Short: "List registrant contacts",
		Args:  cobra.NoArgs,
		RunE: domainRun(func(ctx context.Context, e *domainEnv, cmd *cobra.Command, _ []string) error {
			search, _ := cmd.Flags().GetString("search")
			return domainContactsList(ctx, e, search)
		}),
	}
	contactsList.Flags().String("search", "", "Only contacts matching this text")
	contacts.AddCommand(contactsList)

	domainCmd.AddCommand(search, check, list, get, order, register, transfer, renew,
		nameservers, autorenew, lock, dnssec, authCode, contacts)
	addOutputFlags(domainCmd)
}

// addOutputFlags adds --output to every leaf command below cmd.
func addOutputFlags(cmd *cobra.Command) {
	for _, c := range cmd.Commands() {
		if c.HasSubCommands() {
			addOutputFlags(c)
			continue
		}
		c.Flags().StringP("output", "o", config.OutputFormatText, "Output format: text|json")
	}
}

func addPaidFlags(cmd *cobra.Command) {
	cmd.Flags().String("card", "", "Card (payment method ID) to charge; default: the organization's default card")
	cmd.Flags().String("accept-terms", "", "Accept this version of the domain registration terms (required with --yes)")
	cmd.Flags().Bool("mit-consent", false, "Consent to automatic renewal charges to the card (needed when auto-renew is on)")
	cmd.Flags().Bool("yes", false, "Skip confirmation prompts")
	cmd.Flags().Bool("no-wait", false, "Do not wait for the registry result")
}

func addOrderItemFlags(cmd *cobra.Command) {
	addPaidFlags(cmd)
	cmd.Flags().Int32("years", 1, "Registration period in years")
	cmd.Flags().String("contact", "", "Registrant contact ID (default: the organization's default contact)")
	cmd.Flags().Bool("no-auto-renew", false, "Do not renew automatically")
	cmd.Flags().Bool("privacy", false, "Add paid WHOIS privacy where the TLD allows it")
	cmd.Flags().StringSlice("nameservers", nil, "Custom nameservers (default: NodeRings DNS)")
	cmd.Flags().Bool("no-dnssec", false, "Do not sign the zone with DNSSEC")
}

func addReauthFlag(cmd *cobra.Command) {
	cmd.Flags().String("reauth-token", "", "Step-up token from POST /v1/auth/reauthenticate (or NR_REAUTH_TOKEN)")
}

func reauthToken(cmd *cobra.Command) string {
	t, _ := cmd.Flags().GetString("reauth-token")
	if t == "" {
		t = os.Getenv("NR_REAUTH_TOKEN")
	}
	return strings.TrimSpace(t)
}

func contactFlag(cmd *cobra.Command) string {
	c, _ := cmd.Flags().GetString("contact")
	return strings.TrimSpace(c)
}

func paidFlags(cmd *cobra.Command) paidOptions {
	var o paidOptions
	o.card, _ = cmd.Flags().GetString("card")
	o.acceptTerms, _ = cmd.Flags().GetString("accept-terms")
	o.mitConsent, _ = cmd.Flags().GetBool("mit-consent")
	o.yes, _ = cmd.Flags().GetBool("yes")
	o.noWait, _ = cmd.Flags().GetBool("no-wait")
	o.card, o.acceptTerms = strings.TrimSpace(o.card), strings.TrimSpace(o.acceptTerms)
	return o
}

func orderItemFromFlags(cmd *cobra.Command, name string, kind generated.V1DomainOrderItemKind) (generated.V1DomainOrderItemInput, paidOptions, error) {
	name = normalizeDomainName(name)
	in := generated.V1DomainOrderItemInput{Kind: &kind, DomainName: &name}
	if kind == generated.DOMAINORDERITEMKINDREGISTER || cmd.Flags().Changed("years") {
		years, _ := cmd.Flags().GetInt32("years")
		if years < 1 || years > 10 {
			return in, paidOptions{}, UsageErrorf("--years must be between 1 and 10")
		}
		in.Years = &years
	}
	noAuto, _ := cmd.Flags().GetBool("no-auto-renew")
	in.AutoRenew = optBoolAlways(!noAuto)
	if privacy, _ := cmd.Flags().GetBool("privacy"); privacy {
		in.WhoisPrivacy = optBoolAlways(true)
	}
	if noDnssec, _ := cmd.Flags().GetBool("no-dnssec"); noDnssec {
		in.Dnssec = optBoolAlways(false)
	}
	if ns, _ := cmd.Flags().GetStringSlice("nameservers"); len(ns) > 0 {
		if len(ns) < 2 || len(ns) > 13 {
			return in, paidOptions{}, UsageErrorf("--nameservers needs 2 to 13 hostnames")
		}
		mode := generated.DOMAINNSMODECUSTOM
		in.NsMode, in.Nameservers = &mode, &ns
	}
	o := paidFlags(cmd)
	if noAuto && o.mitConsent {
		return in, o, UsageErrorf("--mit-consent and --no-auto-renew contradict each other")
	}
	return in, o, nil
}

// domainRun builds the environment from flags and config, then runs fn.
func domainRun(fn func(ctx context.Context, e *domainEnv, cmd *cobra.Command, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		output, err := resolveOutputFlag(cmd)
		if err != nil {
			return err
		}
		cfg, err := config.NewLoader().Load()
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		portal := cfg.Frontend.BaseURL
		if dev := GetDevFrontendURL(cmd); dev != "" {
			portal = dev
		}
		if portal == "" {
			portal = config.DefaultFrontendBaseURL
		}
		client, err := getAuthenticatedAPIClient(cmd)
		if err != nil {
			return err
		}
		e := &domainEnv{
			client: client,
			out:    os.Stdout,
			errOut: os.Stderr,
			json:   output == config.OutputFormatJSON,
			portal: portal,
			wait:   defaultDomainWait(),
		}
		if isStdinTerminal() {
			e.confirm = confirmYesNo
		}
		return fn(cmd.Context(), e, cmd, args)
	}
}

func normalizeDomainName(s string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
}

// ---------------------------------------------------------------- read

func domainSearch(ctx context.Context, e *domainEnv, query string, tlds []string, suggestions bool) error {
	body := generated.DomainSearchServiceSearchDomainsJSONRequestBody{Query: &query}
	if len(tlds) > 0 {
		clean := make([]string, 0, len(tlds))
		for _, t := range tlds {
			clean = append(clean, strings.TrimPrefix(strings.TrimSpace(t), "."))
		}
		body.Tlds = &clean
	}
	if suggestions {
		body.IncludeSuggestions = &suggestions
	}
	res, err := domainCall[generated.V1SearchDomainsResponse](ctx, e, "search domains", func(c *generated.Client) (*http.Response, error) {
		return c.DomainSearchServiceSearchDomains(ctx, body)
	})
	if err != nil {
		return err
	}
	if e.json {
		return writeJSONTo(e.out, res)
	}
	return printSearchResults(e, derefSlice(res.Results))
}

func domainCheck(ctx context.Context, e *domainEnv, names []string) error {
	clean := make([]string, 0, len(names))
	for _, n := range names {
		clean = append(clean, normalizeDomainName(n))
	}
	res, err := domainCall[generated.V1CheckDomainsResponse](ctx, e, "check domains", func(c *generated.Client) (*http.Response, error) {
		return c.DomainSearchServiceCheckDomains(ctx, generated.DomainSearchServiceCheckDomainsJSONRequestBody{Names: &clean})
	})
	if err != nil {
		return err
	}
	if e.json {
		return writeJSONTo(e.out, res)
	}
	return printSearchResults(e, derefSlice(res.Results))
}

func printSearchResults(e *domainEnv, rows []generated.V1DomainSearchResult) error {
	if len(rows) == 0 {
		outln(e.out, "No results.")
		return nil
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	outln(tw, "NAME\tSTATUS\tFIRST YEAR\tRENEWAL\tNOTE")
	for _, r := range rows {
		cur := deref(r.Currency)
		price := func(p string) string {
			if p == "" {
				return "-"
			}
			return p + " " + cur
		}
		note := deref(r.Reason)
		switch {
		case deref(r.OwnedByCaller):
			note = "yours"
		case deref(r.PriceGapWarning):
			note = strings.TrimSpace(note + " renewal costs more than the first year")
		case deref(r.Eligibility) == generated.TLDELIGIBILITYRESIDENTSONLY && note == "":
			note = deref(r.EligibilityNote)
		}
		outf(tw, "%s\t%s\t%s\t%s\t%s\n", deref(r.Name), stateLabel(string(deref(r.Availability)), "DOMAIN_AVAILABILITY_"),
			price(deref(r.FirstYearPrice)), price(deref(r.RenewalPrice)), orDash(note))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	outln(e.out, "Prices exclude tax.")
	return nil
}

func domainList(ctx context.Context, e *domainEnv, params generated.RegisteredDomainServiceListRegisteredDomainsParams) error {
	res, err := domainCall[generated.V1ListRegisteredDomainsResponse](ctx, e, "list domains", func(c *generated.Client) (*http.Response, error) {
		return c.RegisteredDomainServiceListRegisteredDomains(ctx, &params)
	})
	if err != nil {
		return err
	}
	if e.json {
		return writeJSONTo(e.out, res)
	}
	rows := derefSlice(res.Domains)
	if len(rows) == 0 {
		outln(e.out, "No domains found.")
		return nil
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	outln(tw, "NAME\tSTATE\tEXPIRES\tAUTO-RENEW\tLOCKED\tDNS")
	for _, d := range rows {
		state := stateLabel(string(deref(d.State)), "REGISTERED_DOMAIN_STATE_")
		if holds := derefSlice(d.Holds); len(holds) > 0 {
			labels := make([]string, 0, len(holds))
			for _, h := range holds {
				labels = append(labels, stateLabel(string(h), "DOMAIN_HOLD_"))
			}
			state += " (hold: " + strings.Join(labels, ", ") + ")"
		}
		outf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", deref(d.Name), state, formatDate(d.ExpiresAt),
			yesNo(deref(d.AutoRenew)), yesNo(deref(d.TransferLock)), nsLabel(d))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if res.TotalCount != nil && int(*res.TotalCount) > len(rows) {
		outf(e.out, "Showing %d of %d domains; use --page.\n", len(rows), *res.TotalCount)
	}
	return nil
}

func domainGet(ctx context.Context, e *domainEnv, name string) error {
	d, err := getRegisteredDomain(ctx, e, name)
	if err != nil {
		return err
	}
	return printDomain(e, d)
}

func getRegisteredDomain(ctx context.Context, e *domainEnv, name string) (*generated.V1RegisteredDomain, error) {
	name = normalizeDomainName(name)
	return domainCall[generated.V1RegisteredDomain](ctx, e, "get domain", func(c *generated.Client) (*http.Response, error) {
		return c.RegisteredDomainServiceGetRegisteredDomain(ctx, name)
	})
}

func printDomain(e *domainEnv, d *generated.V1RegisteredDomain) error {
	if e.json {
		return writeJSONTo(e.out, d)
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	row := func(k, v string) { outf(tw, "%s:\t%s\n", k, orDash(v)) }
	row("Name", deref(d.Name))
	row("State", stateLabel(string(deref(d.State)), "REGISTERED_DOMAIN_STATE_"))
	if holds := derefSlice(d.Holds); len(holds) > 0 {
		labels := make([]string, 0, len(holds))
		for _, h := range holds {
			labels = append(labels, stateLabel(string(h), "DOMAIN_HOLD_"))
		}
		row("Holds", strings.Join(labels, ", "))
	}
	row("Registrar", deref(d.RegistrarName))
	row("Registered", formatDate(d.RegisteredAt))
	row("Expires", formatDate(d.ExpiresAt))
	row("Renew by", formatDate(d.RenewBy))
	ar := yesNo(deref(d.AutoRenew))
	if r := d.Renewal; r != nil && deref(d.AutoRenew) && r.NextAttemptAt != nil {
		ar += " (next attempt " + formatDate(r.NextAttemptAt) + ")"
	}
	row("Auto-renew", ar)
	if r := d.Renewal; r != nil && deref(r.RenewalPrice) != "" {
		row("Renewal price", deref(r.RenewalPrice)+" "+deref(r.Currency)+" per year")
	}
	lock := yesNo(deref(d.TransferLock))
	if d.TransferLockUntil != nil {
		lock += " (60-day lock until " + formatDate(d.TransferLockUntil) + ")"
	}
	row("Transfer lock", lock)
	row("WHOIS privacy", yesNo(deref(d.WhoisPrivacy)))
	row("DNS", nsLabel(*d))
	row("Nameservers", strings.Join(derefSlice(d.Nameservers), ", "))
	if s := d.Dnssec; s != nil {
		row("DNSSEC", stateLabel(string(deref(s.Mode)), "DOMAIN_DNSSEC_MODE_")+", "+stateLabel(string(deref(s.Status)), "DOMAIN_DNSSEC_STATUS_"))
	}
	row("Registrant", deref(d.RegistrantDisplayName))
	if v := d.Verification; v != nil && deref(v.Status) == generated.DOMAINVERIFICATIONSTATUSPENDING {
		row("Verification", "pending: confirm the email sent to "+deref(v.Email)+" by "+formatDate(v.Deadline))
	}
	if deref(d.OperationPending) {
		row("Note", "updating at the registry...")
	}
	return tw.Flush()
}

func domainContactsList(ctx context.Context, e *domainEnv, search string) error {
	size := int32(100)
	params := generated.DomainContactServiceListDomainContactsParams{Search: optString(search), PageSize: &size}
	res, err := domainCall[generated.V1ListDomainContactsResponse](ctx, e, "list domain contacts", func(c *generated.Client) (*http.Response, error) {
		return c.DomainContactServiceListDomainContacts(ctx, &params)
	})
	if err != nil {
		return err
	}
	if e.json {
		return writeJSONTo(e.out, res)
	}
	rows := derefSlice(res.Contacts)
	if len(rows) == 0 {
		outf(e.out, "No contacts. Create one in the portal: %s\n", strings.TrimRight(e.portal, "/")+"/organization/domains/contacts")
		return nil
	}
	tw := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	outln(tw, "ID\tNAME\tEMAIL\tCOUNTRY\tDOMAINS\tDEFAULT")
	for _, c := range rows {
		name := strings.TrimSpace(deref(c.FirstName) + " " + deref(c.LastName))
		if org := deref(c.Organization); org != "" {
			name += " (" + org + ")"
		}
		outf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", deref(c.Id), name, deref(c.Email), deref(c.Country), deref(c.DomainCount), yesNo(deref(c.IsDefault)))
	}
	return tw.Flush()
}

// ---------------------------------------------------------------- paid

func domainOrder(ctx context.Context, e *domainEnv, item generated.V1DomainOrderItemInput, contact string, o paidOptions) error {
	key := uuid.NewString()
	items := []generated.V1DomainOrderItemInput{item}
	body := generated.DomainOrderServiceCreateDomainOrderJSONRequestBody{Items: &items, IdempotencyKey: &key, ContactId: optString(contact)}
	order, err := domainCall[generated.V1DomainOrder](ctx, e, "create domain order", func(c *generated.Client) (*http.Response, error) {
		return c.DomainOrderServiceCreateDomainOrder(ctx, body)
	})
	if err != nil {
		return explainDomainOrderError(e, "", err)
	}
	return payDomainOrder(ctx, e, order, o)
}

func domainTransfer(ctx context.Context, e *domainEnv, item generated.V1DomainOrderItemInput, authCode string, keepNS bool, contact string, o paidOptions) error {
	name := deref(item.DomainName)
	names := []string{name}
	res, err := domainCall[generated.V1CheckTransferResponse](ctx, e, "check transfer", func(c *generated.Client) (*http.Response, error) {
		return c.DomainSearchServiceCheckTransfer(ctx, generated.DomainSearchServiceCheckTransferJSONRequestBody{Names: &names})
	})
	if err != nil {
		return err
	}
	results := derefSlice(res.Results)
	if len(results) == 0 {
		return fmt.Errorf("transfer check returned no result for %s", name)
	}
	r := results[0]
	if !deref(r.Transferable) {
		return fmt.Errorf("%s cannot be transferred: %s", name, orDash(deref(r.Reason)))
	}
	for _, w := range derefSlice(r.Warnings) {
		outf(e.errOut, "%s %s\n", markWarn(), w)
	}
	if deref(r.IncludesRenewalYear) {
		outln(e.errOut, "The transfer adds one year to the registration.")
	}
	if deref(r.AuthCodeRequired) && authCode == "" {
		if e.confirm == nil || o.yes {
			return UsageErrorf("an auth code is required: pass --auth-code or set NR_DOMAIN_AUTH_CODE")
		}
		code, err := promptString("Auth code from the current registrar", "")
		if err != nil {
			return err
		}
		authCode = strings.TrimSpace(code)
		if authCode == "" {
			return errors.New("an auth code is required")
		}
	}
	if authCode != "" {
		item.AuthCode = &authCode
	}
	if keepNS {
		item.ImportNameserversFromRegistry = optBoolAlways(true)
	}
	return domainOrder(ctx, e, item, contact, o)
}

func domainRenew(ctx context.Context, e *domainEnv, name string, years int32, o paidOptions) error {
	if years < 1 || years > 10 {
		return UsageErrorf("--years must be between 1 and 10")
	}
	name = normalizeDomainName(name)
	key := uuid.NewString()
	body := generated.RegisteredDomainServiceRenewDomainJSONRequestBody{Years: &years, IdempotencyKey: &key}
	order, err := domainCall[generated.V1DomainOrder](ctx, e, "renew domain", func(c *generated.Client) (*http.Response, error) {
		return c.RegisteredDomainServiceRenewDomain(ctx, name, body)
	})
	if err != nil {
		return explainDomainError(e, name, err)
	}
	return payDomainOrder(ctx, e, order, o)
}

// ---------------------------------------------------------------- settings

func domainSetNameservers(ctx context.Context, e *domainEnv, name string, ns []string, noderings bool) error {
	name = normalizeDomainName(name)
	body := generated.RegisteredDomainServiceSetDomainNameserversJSONRequestBody{}
	switch {
	case noderings && len(ns) > 0:
		return UsageErrorf("pass either --noderings or nameservers, not both")
	case noderings:
		mode := generated.DOMAINNSMODENODERINGS
		body.NsMode = &mode
	case len(ns) < 2 || len(ns) > 13:
		return UsageErrorf("pass 2 to 13 nameservers, or --noderings")
	default:
		mode := generated.DOMAINNSMODECUSTOM
		body.NsMode, body.Nameservers = &mode, &ns
	}
	d, err := domainCall[generated.V1RegisteredDomain](ctx, e, "set nameservers", func(c *generated.Client) (*http.Response, error) {
		return c.RegisteredDomainServiceSetDomainNameservers(ctx, name, body)
	})
	if err != nil {
		return explainDomainError(e, name, err)
	}
	return printDomainUpdate(e, d, "Nameservers updated for "+name+".")
}

func domainAutoRenew(ctx context.Context, e *domainEnv, name string, on bool, card string, consent, yes bool) error {
	name = normalizeDomainName(name)
	body := generated.RegisteredDomainServiceSetDomainAutoRenewJSONRequestBody{AutoRenew: &on}
	if on {
		if !consent {
			if yes || e.confirm == nil {
				return UsageErrorf("turning auto-renew on needs your consent to automatic card charges: pass --mit-consent")
			}
			if err := askOrCancel(e, "Charge the card automatically to renew "+name+" before it expires? You can turn this off any time.", "pass --mit-consent"); err != nil {
				return err
			}
			consent = true
		}
		body.MitConsent = &consent
		body.PaymentMethodId = optString(strings.TrimSpace(card))
	}
	d, err := domainCall[generated.V1RegisteredDomain](ctx, e, "set auto-renew", func(c *generated.Client) (*http.Response, error) {
		return c.RegisteredDomainServiceSetDomainAutoRenew(ctx, name, body)
	})
	if err != nil {
		return explainDomainError(e, name, err)
	}
	return printDomainUpdate(e, d, fmt.Sprintf("Auto-renew %s for %s.", onOff(on), name))
}

func domainLock(ctx context.Context, e *domainEnv, name string, locked bool, reauth string) error {
	name = normalizeDomainName(name)
	if !locked && reauth == "" {
		return reauthNeeded(e, name, "Unlocking a domain")
	}
	body := generated.RegisteredDomainServiceSetDomainTransferLockJSONRequestBody{Locked: &locked, ReauthToken: optString(reauth)}
	d, err := domainCall[generated.V1RegisteredDomain](ctx, e, "set transfer lock", func(c *generated.Client) (*http.Response, error) {
		return c.RegisteredDomainServiceSetDomainTransferLock(ctx, name, body)
	})
	if err != nil {
		return explainDomainError(e, name, err)
	}
	return printDomainUpdate(e, d, fmt.Sprintf("Transfer lock %s for %s.", onOff(locked), name))
}

func domainDnssec(ctx context.Context, e *domainEnv, name, mode string, ds []string) error {
	name = normalizeDomainName(name)
	body := generated.RegisteredDomainServiceSetDomainDnssecJSONRequestBody{}
	var m generated.V1DomainDnssecMode
	switch strings.ToLower(mode) {
	case "managed", "on":
		m = generated.DOMAINDNSSECMODEMANAGED
	case "off":
		m = generated.DOMAINDNSSECMODEOFF
	case "custom":
		m = generated.DOMAINDNSSECMODECUSTOM
		if len(ds) == 0 {
			return UsageErrorf("custom DNSSEC needs at least one --ds record")
		}
		records := make([]generated.V1DomainDsRecord, 0, len(ds))
		for _, s := range ds {
			r, err := parseDSRecord(s)
			if err != nil {
				return err
			}
			records = append(records, r)
		}
		body.DsRecords = &records
	default:
		return UsageErrorf("DNSSEC mode must be managed, off or custom")
	}
	if m != generated.DOMAINDNSSECMODECUSTOM && len(ds) > 0 {
		return UsageErrorf("--ds is only used with custom")
	}
	body.Mode = &m
	d, err := domainCall[generated.V1RegisteredDomain](ctx, e, "set DNSSEC", func(c *generated.Client) (*http.Response, error) {
		return c.RegisteredDomainServiceSetDomainDnssec(ctx, name, body)
	})
	if err != nil {
		return explainDomainError(e, name, err)
	}
	return printDomainUpdate(e, d, fmt.Sprintf("DNSSEC set to %s for %s.", strings.ToLower(mode), name))
}

func parseDSRecord(s string) (generated.V1DomainDsRecord, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 4 {
		return generated.V1DomainDsRecord{}, UsageErrorf("--ds %q: want key-tag:algorithm:digest-type:digest", s)
	}
	nums := make([]int64, 3)
	for i := range 3 {
		n, err := strconv.ParseUint(parts[i], 10, 16)
		if err != nil {
			return generated.V1DomainDsRecord{}, UsageErrorf("--ds %q: %q is not a number", s, parts[i])
		}
		nums[i] = int64(n)
	}
	digest := strings.ToUpper(parts[3])
	return generated.V1DomainDsRecord{KeyTag: &nums[0], Algorithm: &nums[1], DigestType: &nums[2], Digest: &digest}, nil
}

func domainAuthCode(ctx context.Context, e *domainEnv, name, reauth string) error {
	name = normalizeDomainName(name)
	if reauth == "" {
		return reauthNeeded(e, name, "Showing the auth code")
	}
	body := generated.RegisteredDomainServiceGetDomainAuthCodeJSONRequestBody{ReauthToken: &reauth}
	res, err := domainCall[generated.V1GetDomainAuthCodeResponse](ctx, e, "get auth code", func(c *generated.Client) (*http.Response, error) {
		return c.RegisteredDomainServiceGetDomainAuthCode(ctx, name, body)
	})
	if err != nil {
		return explainDomainError(e, name, err)
	}
	if e.json {
		return writeJSONTo(e.out, res)
	}
	outln(e.out, deref(res.AuthCode))
	if res.ExpiresAt != nil {
		outf(e.errOut, "Valid until %s. Treat it like a password.\n", res.ExpiresAt.Format(time.RFC3339))
	}
	return nil
}

// reauthNeeded explains how to do a step-up action the CLI cannot do itself:
// it does not ask for passwords, and service accounts cannot re-authenticate.
func reauthNeeded(e *domainEnv, name, what string) error {
	return fmt.Errorf("%s needs a fresh sign-in (password and/or two-factor code), which the CLI does not ask for. "+
		"Do it in the portal: %s, or pass a step-up token from POST /v1/auth/reauthenticate with --reauth-token (or NR_REAUTH_TOKEN). "+
		"Service accounts cannot do this", what, e.domainURL(name))
}

// explainDomainError adds next steps to RegisteredDomainService error reasons.
func explainDomainError(e *domainEnv, name string, err error) error {
	switch api.ErrorReason(err) {
	case "REAUTH_REQUIRED":
		return reauthNeeded(e, name, "This action")
	case "MIT_CONSENT_REQUIRED":
		return errors.New("auto-renew needs your consent to automatic card charges: pass --mit-consent")
	case "NO_PAYMENT_METHOD":
		return fmt.Errorf("no usable card for renewals. Add a card in the portal: %s", e.domainURL(name))
	case "TRANSFER_LOCK_ACTIVE":
		if until := api.ErrorMetadata(err, "until"); until != "" {
			return fmt.Errorf("%s is in a 60-day transfer lock until %s", name, until)
		}
	case "DOMAIN_ON_HOLD":
		if hold := api.ErrorMetadata(err, "hold"); hold != "" {
			return fmt.Errorf("%s has a %s hold that blocks this action; see %s", name, hold, e.domainURL(name))
		}
	case "OPERATION_PENDING":
		return fmt.Errorf("an earlier change to %s is still being applied at the registry; try again in a few minutes", name)
	case "AUTO_RENEW_ALREADY_CHARGED":
		return fmt.Errorf("this term's renewal of %s is already paid, so auto-renew cannot be turned off now", name)
	}
	return err
}

func printDomainUpdate(e *domainEnv, d *generated.V1RegisteredDomain, msg string) error {
	if e.json {
		return writeJSONTo(e.out, d)
	}
	outln(e.out, msg)
	if deref(d.OperationPending) {
		outln(e.out, "The registry is applying the change; it can take a few minutes.")
	}
	return nil
}

// ---------------------------------------------------------------- helpers

func nsLabel(d generated.V1RegisteredDomain) string {
	switch deref(d.NsMode) {
	case generated.DOMAINNSMODENODERINGS:
		return "NodeRings"
	case generated.DOMAINNSMODECUSTOM:
		return "custom"
	}
	return "-"
}

func formatDate(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	return t.UTC().Format("2006-01-02")
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optBool(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

func optBoolAlways(b bool) *bool { return &b }

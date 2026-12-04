# Domains

`nr domain` searches, registers, transfers and manages domain names registered through
NodeRings. It works with a service account token (`NR_API_TOKEN`) or an `nr auth login` session.

```bash
nr domain search evergreen-coffee --tld com,io
nr domain check evergreen-coffee.com
nr domain contacts list
nr domain register evergreen-coffee.com --years 1 --contact <contact-id>
nr domain list
nr domain get evergreen-coffee.com
```

Every command takes `--output json` (`-o json`).

## Paying for domains

Domains are paid **by card only**; account credit and coupons do not apply. `register`,
`transfer` and `renew`:

1. create an order and show the price with tax,
2. ask you to accept the current domain registration terms (version and link are shown),
3. ask for consent to automatic renewal charges when auto-renew is on (the default),
4. ask to confirm the charge,
5. charge `--card <payment-method-id>` or the organization's default card, and
6. wait until the registry confirms (`--no-wait` to skip; `nr domain order <id>` shows it later).

Acceptance is never implied. With `--yes` (no prompts) pass the terms version and consent
explicitly:

```bash
nr domain register evergreen-coffee.com --contact <contact-id> \
  --accept-terms 2026-12-01 --mit-consent --yes
nr domain register evergreen-coffee.com --contact <contact-id> \
  --accept-terms 2026-12-01 --no-auto-renew --yes
```

If no card is on file, or the card asks for **3-D Secure**, the CLI cannot finish the purchase
(the bank's check only runs in a browser). Nothing is charged; the command prints the portal
link where the same order can be paid.

Failed items are never charged. A partially completed order charges only the domains that were
registered, and the command exits with status 1.

## Transfers

Unlock the domain at the current registrar and get its auth code, then:

```bash
NR_DOMAIN_AUTH_CODE='...' nr domain transfer example.com --keep-nameservers
```

## Settings

```bash
nr domain nameservers set example.com --noderings
nr domain nameservers set example.com ns1.example.net ns2.example.net
nr domain autorenew on example.com --mit-consent
nr domain autorenew off example.com
nr domain lock on example.com
nr domain dnssec example.com managed
nr domain dnssec example.com custom --ds 12345:13:2:<digest>
nr domain renew example.com --years 1
```

## Sensitive actions

`nr domain auth-code` and `nr domain lock off` need a fresh sign-in (password and/or
two-factor code). The CLI does not ask for your password: it prints the portal link instead.
Callers that already hold a step-up token from `POST /v1/auth/reauthenticate` can pass it with
`--reauth-token` (or `NR_REAUTH_TOKEN`). Service accounts cannot do these actions.

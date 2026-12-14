package billing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	authzObjBilling = "billing"
	authzActRead    = "read"
	authzActAdmin   = "admin"

	defaultCurrency          = "usd"
	defaultIdempotencyTTL    = 24 * time.Hour
	defaultExportLimit       = 500
	maxExportLimit           = 5000
	maxBillingBodyBytes      = 1 << 20 // 1 MiB
	headerRateRemaining      = "X-RateLimit-Remaining"
	ulidAlphabet             = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	ulidLength               = 26
	topicUsageBudgetThresh   = "usage.budget.threshold"
	topicUsageBudgetExceeded = "usage.budget.exceeded"
	repoKeyBudgetEventsWired = "billing.meter.budget_events_wired"
)

// Config configures the INFER-CREDITS HTTP handler.
type Config struct {
	Store           *storebilling.Store
	Meter           *meter.Meter
	UsageMeter      ports.UsageMeter
	PriceCatalog    ports.PriceCatalog
	Budgets         ports.UsageBudgetRepo
	Billing         ports.Billing
	Reconciler      *Reconciler
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	IdempotencyTTL  time.Duration
	Enforcer        *enforcer.Enforcer
	AuditRecorder   enforcer.AuditRecorder
	Bus             ports.Bus
	BudgetSink      ports.BudgetEventSink
	Mail            ports.Mail
	Instruments     *telemetry.Instruments
	Logger          *slog.Logger
	Clock           ports.Clock
	ServiceName     string
}

// Handler serves all INFER-CREDITS / CR-012 billing endpoints on hugo-cloud.
type Handler struct {
	store           *storebilling.Store
	meter           *meter.Meter
	usageMeter      ports.UsageMeter
	priceCatalog    ports.PriceCatalog
	budgets         ports.UsageBudgetRepo
	billing         ports.Billing
	reconciler      *Reconciler
	idempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	idempotencyTTL  time.Duration
	idempotency     *httpx.IdempotencyMiddleware
	enforcer        *enforcer.Enforcer
	auditRecorder   enforcer.AuditRecorder
	bus             ports.Bus
	budgetSink      ports.BudgetEventSink
	mail            ports.Mail
	instruments     *telemetry.Instruments
	logger          *slog.Logger
	clock           ports.Clock
	serviceName     string

	// Serializes SQLite webhook write transactions to prevent SQLITE_BUSY under
	// concurrent duplicate webhook deliveries while Postgres relies on row locks.
	webhookMu sync.Mutex
}

// New constructs a billing Handler from cfg.
func New(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("billing: store must not be nil")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	svc := strings.TrimSpace(cfg.ServiceName)
	if svc == "" {
		svc = "hugo-cloud"
	}
	idemTTL := cfg.IdempotencyTTL
	if idemTTL <= 0 {
		idemTTL = defaultIdempotencyTTL
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = newMemoryIdempotencyRepo()
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:         idemRepo,
		Clock:        clk,
		TTL:          idemTTL,
		MaxBodyBytes: maxBillingBodyBytes,
	})

	budgetEventSink := NewBudgetEventBusSink(cfg.Bus, cfg.BudgetSink, svc)

	m := cfg.Meter
	if m == nil {
		meterOpts := []meter.Option{
			meter.WithClock(clk),
			meter.WithLogger(logger),
			meter.WithServiceName(svc),
		}
		if cfg.Instruments != nil {
			meterOpts = append(meterOpts, meter.WithInstruments(cfg.Instruments))
		}
		if budgetEventSink != nil {
			meterOpts = append(meterOpts, meter.WithBudgetEvents(budgetEventSink, nil))
		}
		if cfg.Mail != nil {
			meterOpts = append(meterOpts, meter.WithMail(cfg.Mail))
		}
		var err error
		m, err = meter.New(cfg.Store, meterOpts...)
		if err != nil {
			return nil, fmt.Errorf("billing: init meter: %w", err)
		}
	} else if cfg.Mail != nil && m.PerUserBudgets() != nil {
		m.PerUserBudgets().SetMail(cfg.Mail)
	}

	usageMeter := cfg.UsageMeter
	if usageMeter == nil {
		usageMeter = m
	}
	priceCatalog := cfg.PriceCatalog
	if priceCatalog == nil {
		priceCatalog = m
	}
	budgets := cfg.Budgets
	if budgets == nil {
		budgets = m.Budgets()
	}
	billingProvider := cfg.Billing
	if billingProvider == nil {
		billingProvider = NewHMACBillingProvider(ProviderConfig{
			Clock: clk,
		})
	}

	return &Handler{
		store:           cfg.Store,
		meter:           m,
		usageMeter:      usageMeter,
		priceCatalog:    priceCatalog,
		budgets:         budgets,
		billing:         billingProvider,
		reconciler:      cfg.Reconciler,
		idempotencyRepo: idemRepo,
		idempotencyTTL:  idemTTL,
		idempotency:     idemMW,
		enforcer:        cfg.Enforcer,
		auditRecorder:   cfg.AuditRecorder,
		bus:             cfg.Bus,
		budgetSink:      cfg.BudgetSink,
		mail:            cfg.Mail,
		instruments:     cfg.Instruments,
		logger:          logger,
		clock:           clk,
		serviceName:     svc,
	}, nil
}

// WrapServer overlays the 10 INFER-CREDITS billing operations onto base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	return &serverWrapper{ServerInterface: base, handler: h}
}

type serverWrapper struct {
	gen.ServerInterface
	handler *Handler
}

func (s *serverWrapper) GetBalance(w http.ResponseWriter, r *http.Request) {
	s.handler.GetBalance(w, r)
}

func (s *serverWrapper) ListUsage(w http.ResponseWriter, r *http.Request, params gen.ListUsageParams) {
	s.handler.ListUsage(w, r, params)
}

func (s *serverWrapper) GetUsageSummary(w http.ResponseWriter, r *http.Request, params gen.GetUsageSummaryParams) {
	s.handler.GetUsageSummary(w, r, params)
}

func (s *serverWrapper) ExportUsage(w http.ResponseWriter, r *http.Request, params gen.ExportUsageParams) {
	s.handler.ExportUsage(w, r, params)
}

func (s *serverWrapper) CreateCheckout(w http.ResponseWriter, r *http.Request, params gen.CreateCheckoutParams) {
	s.handler.CreateCheckout(w, r, params)
}

func (s *serverWrapper) ListInvoices(w http.ResponseWriter, r *http.Request, params gen.ListInvoicesParams) {
	s.handler.ListInvoices(w, r, params)
}

func (s *serverWrapper) ReceiveBillingWebhook(w http.ResponseWriter, r *http.Request, params gen.ReceiveBillingWebhookParams) {
	s.handler.ReceiveBillingWebhook(w, r, params)
}

func (s *serverWrapper) GetBillingBudget(w http.ResponseWriter, r *http.Request, params gen.GetBillingBudgetParams) {
	s.handler.GetBillingBudget(w, r, params)
}

func (s *serverWrapper) PutBillingBudget(w http.ResponseWriter, r *http.Request, params gen.PutBillingBudgetParams) {
	s.handler.PutBillingBudget(w, r, params)
}

func (s *serverWrapper) GetPerUserBudget(w http.ResponseWriter, r *http.Request) {
	s.handler.GetPerUserBudget(w, r)
}

func (s *serverWrapper) PutPerUserBudget(w http.ResponseWriter, r *http.Request, params gen.PutPerUserBudgetParams) {
	s.handler.PutPerUserBudget(w, r, params)
}

func (s *serverWrapper) ListPriceList(w http.ResponseWriter, r *http.Request, params gen.ListPriceListParams) {
	s.handler.ListPriceList(w, r, params)
}

type smtpMailSender struct {
	addr string
}

func (s *smtpMailSender) Send(ctx context.Context, msg ports.MailMessage) (ports.MailReceipt, error) {
	if s == nil || strings.TrimSpace(s.addr) == "" {
		return ports.MailReceipt{}, errors.New("smtp: address not configured")
	}
	if len(msg.To) == 0 {
		return ports.MailReceipt{}, errors.New("smtp: recipient list is empty")
	}
	from := strings.TrimSpace(msg.From)
	if from == "" {
		from = meter.DefaultBudgetAlertSender
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return ports.MailReceipt{}, err
	}
	host, _, _ := net.SplitHostPort(s.addr)
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return ports.MailReceipt{}, err
	}
	defer func() { _ = client.Close() }()
	if err := client.Mail(from); err != nil {
		return ports.MailReceipt{}, err
	}
	for _, rcpt := range msg.To {
		if err := client.Rcpt(strings.TrimSpace(rcpt)); err != nil {
			return ports.MailReceipt{}, err
		}
	}
	w, err := client.Data()
	if err != nil {
		return ports.MailReceipt{}, err
	}
	payload := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		from, strings.Join(msg.To, ", "), strings.ReplaceAll(strings.ReplaceAll(msg.Subject, "\r", ""), "\n", ""), msg.TextBody)
	if _, err := io.WriteString(w, payload); err != nil {
		_ = w.Close()
		return ports.MailReceipt{}, err
	}
	if err := w.Close(); err != nil {
		return ports.MailReceipt{}, err
	}
	_ = client.Quit()
	return ports.MailReceipt{
		ProviderMessageID: msg.IdempotencyKey,
		AcceptedAt:        time.Now().UTC(),
	}, nil
}

// WireApp wires INFER-CREDITS HTTP endpoints (app.RoleAPI) and the nightly
// reconciliation job (app.RoleScheduler) into hugo-cloud from append-only
// cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil {
		return
	}
	if a.Config.Role != app.RoleAPI && a.Config.Role != app.RoleScheduler {
		return
	}

	var billStore *storebilling.Store
	var m *meter.Meter
	var budgetEventsWired bool
	var provider ports.Billing
	var enf *enforcer.Enforcer
	var auditRec enforcer.AuditRecorder
	var idemRepo ports.Repo[httpx.IdempotencyRecord]
	var reconFetcher UpstreamTotalsFetcher

	if e, ok := a.Enforcer.(*enforcer.Enforcer); ok && e != nil {
		enf = e
	}

	if a.Repos != nil {
		idemRepo = a.Repos.Idempotency
		if enf == nil {
			if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
				if e, ok := raw.(*enforcer.Enforcer); ok && e != nil {
					enf = e
				}
			}
		}
		if raw, ok := a.Repos.Lookup("billing.store"); ok {
			if st, ok := raw.(*storebilling.Store); ok && st != nil {
				billStore = st
			}
		}
		if raw, ok := a.Repos.Lookup("billing.meter"); ok {
			if mt, ok := raw.(*meter.Meter); ok && mt != nil {
				m = mt
			}
		}
		if raw, ok := a.Repos.Lookup(repoKeyBudgetEventsWired); ok {
			if wiredMeter, ok := raw.(*meter.Meter); ok && wiredMeter != nil && wiredMeter == m {
				budgetEventsWired = true
			}
		}
		if raw, ok := a.Repos.Lookup("billing.provider"); ok {
			if p, ok := raw.(ports.Billing); ok && p != nil {
				provider = p
			}
		}
		if raw, ok := a.Repos.Lookup("billing.recon_fetcher"); ok {
			if f, ok := raw.(UpstreamTotalsFetcher); ok && f != nil {
				reconFetcher = f
			}
		}
		if raw, ok := a.Repos.Lookup("audit.chain"); ok {
			if chain, ok := raw.(*approvals.AuditChain); ok && chain != nil {
				auditRec = enforcer.NewAuditChainAdapter(chain)
			}
		}
		if auditRec == nil {
			if raw, ok := a.Repos.Lookup("authz.refusal_auditor"); ok {
				if rec, ok := raw.(enforcer.AuditRecorder); ok {
					auditRec = rec
				}
			}
		}

		if billStore == nil || auditRec == nil {
			if rawCore, ok := a.Repos.Lookup("core.store"); ok {
				if coreSt, ok := rawCore.(*corestore.Store); ok && coreSt != nil && coreSt.DB() != nil {
					if auditRec == nil {
						if appStore, err := approvals.OpenGORM(coreSt.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
							auditRec = enforcer.NewAuditChainAdapter(appStore.AuditChain())
							a.Repos.Register("audit.chain", appStore.AuditChain())
						}
					}
					if billStore == nil {
						dialect := storebilling.DialectPostgres
						if coreSt.Dialect() == corestore.DialectSQLite {
							dialect = storebilling.DialectSQLite
						}
						if st, err := storebilling.New(dialect, coreSt.DB(), storebilling.WithClock(a.Clock), storebilling.WithLogger(a.Logger)); err == nil {
							billStore = st
							a.Repos.Register("billing.store", billStore)
						}
					}
				}
			}
		}
	}

	if billStore == nil {
		return
	}

	var inst *telemetry.Instruments
	if a.Telemetry != nil {
		inst = a.Telemetry.Instruments
	}

	var mailProvider ports.Mail
	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup("mail.provider"); ok {
			if mp, ok := raw.(ports.Mail); ok && mp != nil {
				mailProvider = mp
			}
		}
	}
	if mailProvider == nil {
		if smtpHost := strings.TrimSpace(os.Getenv("SMTP_HOST")); smtpHost != "" {
			smtpPort := strings.TrimSpace(os.Getenv("SMTP_PORT"))
			if smtpPort == "" {
				smtpPort = "1025"
			}
			mailProvider = &smtpMailSender{addr: net.JoinHostPort(smtpHost, smtpPort)}
			if a.Repos != nil {
				a.Repos.Register("mail.provider", mailProvider)
			}
		}
	}

	if m == nil || (a.Bus != nil && !budgetEventsWired) {
		budgetSink := NewBudgetEventBusSink(a.Bus, nil, a.Config.ServiceName)
		meterOpts := []meter.Option{
			meter.WithClock(a.Clock),
			meter.WithLogger(a.Logger),
			meter.WithServiceName(a.Config.ServiceName),
			meter.WithBudgetEvents(budgetSink, nil),
		}
		if mailProvider != nil {
			meterOpts = append(meterOpts, meter.WithMail(mailProvider))
		}
		if inst != nil {
			meterOpts = append(meterOpts, meter.WithInstruments(inst))
		}
		if mt, err := meter.New(billStore, meterOpts...); err == nil {
			m = mt
			if a.Repos != nil {
				a.Repos.Register("billing.meter", m)
				if a.Bus != nil {
					a.Repos.Register(repoKeyBudgetEventsWired, m)
				}
			}
		}
	} else if mailProvider != nil && m.PerUserBudgets() != nil {
		m.PerUserBudgets().SetMail(mailProvider)
	}

	if provider == nil {
		provider = NewHMACBillingProvider(ProviderConfig{
			Secrets:            a.Secrets,
			WebhookSecretRef:   DefaultWebhookSecretRef,
			FallbackSecretRefs: billingWebhookFallbackRefs(a.Config),
			CheckoutBaseURL:    strings.TrimSpace(os.Getenv("BILLING_CHECKOUT_BASE_URL")),
			CheckoutEndpoint:   strings.TrimSpace(os.Getenv("BILLING_CHECKOUT_ENDPOINT")),
			Clock:              a.Clock,
		})
		if a.Repos != nil {
			a.Repos.Register("billing.provider", provider)
		}
	}

	if reconFetcher == nil {
		bifrostUsageURL := strings.TrimSpace(os.Getenv("BIFROST_USAGE_URL"))
		if bifrostUsageURL == "" {
			bifrostUsageURL = strings.TrimSpace(a.Config.BifrostURL)
		}
		if bifrostUsageURL != "" {
			reconFetcher = &BifrostTotalsClient{
				BaseURL:       bifrostUsageURL,
				AdminUsername: upstream.DefaultAdminUsername,
				AdminKeyRef:   upstream.DefaultAdminKeySecretRef,
				Secrets:       a.Secrets,
			}
		}
	}

	recon, _ := NewReconciler(ReconcileConfig{
		Store:       billStore,
		Meter:       m,
		Fetcher:     reconFetcher,
		Bus:         a.Bus,
		Instruments: inst,
		Clock:       a.Clock,
		Logger:      a.Logger,
		ServiceName: a.Config.ServiceName,
	})
	if recon != nil && a.Repos != nil {
		a.Repos.Register("billing.reconciler", recon)
	}

	if a.Config.Role == app.RoleScheduler && recon != nil {
		a.AddRoleRunner(app.RoleScheduler, recon.RunLoop)
		return
	}

	if a.Config.Role == app.RoleAPI {
		h, err := New(Config{
			Store:           billStore,
			Meter:           m,
			Billing:         provider,
			Reconciler:      recon,
			IdempotencyRepo: idemRepo,
			Enforcer:        enf,
			AuditRecorder:   auditRec,
			Bus:             a.Bus,
			Mail:            mailProvider,
			Instruments:     inst,
			Logger:          a.Logger,
			Clock:           a.Clock,
			ServiceName:     a.Config.ServiceName,
		})
		if err != nil {
			return
		}
		a.Server = WrapServer(a.Server, h)
	}
}

// GetBalance handles GET /api/v1/billing/balance (billing:read).
func (h *Handler) GetBalance(w http.ResponseWriter, r *http.Request) {
	ctx, principal, ok := h.authorize(w, r, "getBalance")
	if !ok {
		return
	}

	bal, updatedAt, err := h.loadCreditBalance(ctx, principal.AccountID)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "balance_read_error")
		httpx.FromError(w, r, err)
		return
	}

	available := bal.BalanceMicros - bal.ReservedMicros
	if available < 0 {
		available = 0
	}

	now := h.clock.Now().UTC()
	_, start, end := billingMonthWindow(now)
	monthlySpend, err := h.monthlyCloudSpend(ctx, principal.AccountID, "", start, end)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "monthly_spend_error")
		httpx.FromError(w, r, err)
		return
	}

	resp := gen.Balance{
		BalanceMicros:           bal.BalanceMicros,
		ReservedMicros:          bal.ReservedMicros,
		AvailableMicros:         available,
		Currency:                defaultCurrency,
		UpdatedAt:               updatedAt,
		MonthlyCloudSpendMicros: &monthlySpend,
	}

	if b, bErr := h.budgets.GetForScope(ctx, ""); bErr == nil {
		limit := b.MonthlyLimitMicros
		pct := b.AlertThresholdPct
		hardStop := b.HardStopEnabled
		resp.MonthlyLimitMicros = &limit
		resp.AlertThresholdPct = &pct
		resp.HardStopEnabled = &hardStop
	} else if !errors.Is(bErr, ports.ErrNotFound) {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "budget_lookup_error")
		httpx.FromError(w, r, bErr)
		return
	}

	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", "balance_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

type usageCursor struct {
	At string `json:"at"`
	ID string `json:"id"`
}

type usageFilter struct {
	HostedBy  ports.HostedBy
	Kind      ports.UsageKind
	CallKind  ports.CallKind
	Provider  string
	Model     string
	SKU       string
	BotID     string
	RunID     string
	RootRunID string
	From      *time.Time
	To        *time.Time
}

// ListUsage handles GET /api/v1/billing/usage (billing:read).
func (h *Handler) ListUsage(w http.ResponseWriter, r *http.Request, params gen.ListUsageParams) {
	ctx, principal, ok := h.authorize(w, r, "listUsage")
	if !ok {
		return
	}

	page, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	var hostedRaw, modeRaw string
	if params.HostedBy != nil {
		hostedRaw = string(*params.HostedBy)
	}
	if params.BillingMode != nil {
		modeRaw = string(*params.BillingMode)
	}
	flt, err := parseUsageFilter(
		hostedRaw, modeRaw,
		derefTrim(params.Kind), derefTrim(params.CallKind),
		derefTrim(params.Provider), derefTrim(params.Model), derefTrim(params.Sku),
		derefTrim(params.BotId), derefTrim(params.RunId), derefTrim(params.RootRunId),
		params.From, params.To,
	)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if cross, cErr := h.isCrossTenantUsageFilter(ctx, principal.AccountID, flt.BotID, flt.RunID, flt.RootRunID); cErr != nil {
		httpx.FromError(w, r, cErr)
		return
	} else if cross {
		enforcer.RejectCrossTenant(w, r, principal, authzObjBilling, authzActRead, h.auditRecorder, h.enforcer, h.logger)
		return
	}

	items, nextCursor, err := h.queryUsagePage(ctx, principal.AccountID, flt, page.Cursor, page.Limit)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if nextCursor != "" {
		httpx.WriteNextLink(w, r, nextCursor)
	}

	var resp gen.ListUsage200JSONResponse
	resp.Body.Items = items
	if nextCursor != "" {
		nc := nextCursor
		resp.Body.NextCursor = &nc
	}
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, flt.BotID, flt.RunID, "usage_list_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// GetUsageSummary handles GET /api/v1/billing/usage/summary (billing:read).
func (h *Handler) GetUsageSummary(w http.ResponseWriter, r *http.Request, params gen.GetUsageSummaryParams) {
	ctx, principal, ok := h.authorize(w, r, "getUsageSummary")
	if !ok {
		return
	}

	groupBy := ports.UsageGroupByHostedBy
	if params.GroupBy != nil && strings.TrimSpace(string(*params.GroupBy)) != "" {
		groupBy = ports.UsageGroupBy(strings.TrimSpace(string(*params.GroupBy)))
	}
	if !groupBy.Valid() {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/group_by", Message: fmt.Sprintf("unsupported group_by %q", groupBy)})
		return
	}

	var hostedRaw, modeRaw string
	if params.HostedBy != nil {
		hostedRaw = string(*params.HostedBy)
	}
	if params.BillingMode != nil {
		modeRaw = string(*params.BillingMode)
	}
	flt, err := parseUsageFilter(
		hostedRaw, modeRaw,
		derefTrim(params.Kind), derefTrim(params.CallKind),
		derefTrim(params.Provider), derefTrim(params.Model), derefTrim(params.Sku),
		derefTrim(params.BotId), derefTrim(params.RunId), derefTrim(params.RootRunId),
		params.From, params.To,
	)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if cross, cErr := h.isCrossTenantUsageFilter(ctx, principal.AccountID, flt.BotID, flt.RunID, flt.RootRunID); cErr != nil {
		httpx.FromError(w, r, cErr)
		return
	} else if cross {
		enforcer.RejectCrossTenant(w, r, principal, authzObjBilling, authzActRead, h.auditRecorder, h.enforcer, h.logger)
		return
	}

	q := ports.UsageQuery{
		From:      flt.From,
		To:        flt.To,
		Kind:      flt.Kind,
		CallKind:  flt.CallKind,
		HostedBy:  flt.HostedBy,
		Provider:  flt.Provider,
		Model:     flt.Model,
		SKU:       flt.SKU,
		BotID:     flt.BotID,
		RunID:     flt.RunID,
		RootRunID: flt.RootRunID,
		GroupBy:   groupBy,
	}

	sum, err := h.usageMeter.Summary(ctx, q)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	// Compute strict HUGO Cloud vs BYOK vs local split over the same filter scope.
	splitQ := q
	splitQ.GroupBy = ports.UsageGroupByHostedBy
	splitSum, err := h.usageMeter.Summary(ctx, splitQ)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	var cloudBilledMicros, byokEstimatedMicros, localEvents int64
	for _, row := range splitSum.Rows {
		switch ports.HostedBy(row.GroupKey) {
		case ports.HostedByHugoCloud:
			cloudBilledMicros += row.BilledCostMicros
		case ports.HostedByBYOK:
			byokEstimatedMicros += row.EstimatedProviderCostMicros
		case ports.HostedByLocal:
			localEvents += row.EventCount
		}
	}

	groups := make([]gen.UsageSummaryGroup, 0, len(sum.Rows))
	var totalSeconds, totalBytes int64
	for _, row := range sum.Rows {
		totalSeconds += row.Seconds
		totalBytes += row.Bytes
		g := gen.UsageSummaryGroup{
			Key:                         row.GroupKey,
			EventCount:                  row.EventCount,
			Tokens:                      tokenCountsToGen(row.Tokens),
			ProviderCostMicros:          row.ProviderCostMicros,
			MarkupMicros:                row.MarkupMicros,
			BilledCostMicros:            row.BilledCostMicros,
			EstimatedProviderCostMicros: row.EstimatedProviderCostMicros,
		}
		if row.Seconds > 0 {
			s := row.Seconds
			g.Seconds = &s
		}
		if row.Bytes > 0 {
			b := row.Bytes
			g.Bytes = &b
		}
		if groupBy == ports.UsageGroupByHostedBy {
			hb := row.GroupKey
			bm := row.GroupKey
			g.HostedBy = &hb
			g.BillingMode = &bm
		} else if flt.HostedBy != "" {
			hb := string(flt.HostedBy)
			bm := string(flt.HostedBy)
			g.HostedBy = &hb
			g.BillingMode = &bm
		}
		groups = append(groups, g)
	}

	resp := gen.UsageSummary{
		GroupBy:                      gen.UsageSummaryGroupBy(groupBy),
		From:                         sum.From,
		To:                           sum.To,
		TotalEvents:                  sum.TotalEvents,
		TotalTokens:                  tokenCountsToGen(sum.TotalTokens),
		TotalProviderCostMicros:      sum.TotalProviderCostMicros,
		TotalMarkupMicros:            sum.TotalMarkupMicros,
		TotalBilledMicros:            sum.TotalBilledCostMicros,
		TotalEstimatedProviderMicros: sum.TotalEstimatedProviderCostMicros,
		CloudBilledMicros:            cloudBilledMicros,
		ByokEstimatedMicros:          byokEstimatedMicros,
		LocalEvents:                  localEvents,
		Groups:                       groups,
	}
	if totalSeconds > 0 {
		resp.TotalSeconds = &totalSeconds
	}
	if totalBytes > 0 {
		resp.TotalBytes = &totalBytes
	}

	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, flt.BotID, flt.RunID, "usage_summary_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// ExportUsage handles GET /api/v1/billing/usage/export (billing:read).
func (h *Handler) ExportUsage(w http.ResponseWriter, r *http.Request, params gen.ExportUsageParams) {
	ctx, principal, ok := h.authorize(w, r, "exportUsage")
	if !ok {
		return
	}

	format := "csv"
	if params.Format != nil && strings.TrimSpace(string(*params.Format)) != "" {
		format = strings.ToLower(strings.TrimSpace(string(*params.Format)))
	} else if accept := strings.ToLower(r.Header.Get("Accept")); strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/csv") {
		format = "json"
	}
	if format != "csv" && format != "json" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/format", Message: "format must be csv or json"})
		return
	}

	page, err := httpx.ParsePageParamsWithBounds(r, defaultExportLimit, maxExportLimit)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	var hostedRaw, modeRaw string
	if params.HostedBy != nil {
		hostedRaw = string(*params.HostedBy)
	}
	if params.BillingMode != nil {
		modeRaw = string(*params.BillingMode)
	}
	flt, err := parseUsageFilter(
		hostedRaw, modeRaw,
		derefTrim(params.Kind), derefTrim(params.CallKind),
		derefTrim(params.Provider), derefTrim(params.Model), derefTrim(params.Sku),
		derefTrim(params.BotId), derefTrim(params.RunId), derefTrim(params.RootRunId),
		params.From, params.To,
	)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if cross, cErr := h.isCrossTenantUsageFilter(ctx, principal.AccountID, flt.BotID, flt.RunID, flt.RootRunID); cErr != nil {
		httpx.FromError(w, r, cErr)
		return
	} else if cross {
		enforcer.RejectCrossTenant(w, r, principal, authzObjBilling, authzActRead, h.auditRecorder, h.enforcer, h.logger)
		return
	}

	items, nextCursor, err := h.queryUsagePage(ctx, principal.AccountID, flt, page.Cursor, page.Limit)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	if nextCursor != "" {
		httpx.WriteNextLink(w, r, nextCursor)
	}

	if format == "json" {
		out := gen.UsageExport{
			ExportedAt: h.clock.Now().UTC(),
			Format:     gen.UsageExportFormat("json"),
			Count:      len(items),
			Items:      items,
		}
		if nextCursor != "" {
			nc := nextCursor
			out.NextCursor = &nc
		}
		h.logEvent(ctx, slog.LevelInfo, principal.AccountID, flt.BotID, flt.RunID, "usage_export_json_ok")
		_ = httpx.WriteJSON(w, http.StatusOK, out)
		return
	}

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{
		"id", "at", "hosted_by", "billing_mode", "kind", "call_kind", "provider",
		"model", "model_ref", "sku", "unit_kind", "quantity",
		"bot_id", "conversation_id", "run_id", "root_run_id",
		"input_tokens", "uncached_input_tokens", "cache_read_tokens", "cache_write_tokens",
		"output_tokens", "reasoning_tokens", "total_tokens", "embedding_tokens",
		"seconds", "bytes", "latency_ms", "outcome",
		"provider_cost_micros", "markup_micros", "billed_cost_micros", "estimated_provider_cost_micros",
		"rate_card_version",
	})
	for _, it := range items {
		_ = cw.Write([]string{
			csvSafe(it.Id),
			it.At.UTC().Format(time.RFC3339),
			csvSafe(it.HostedBy),
			csvSafe(it.BillingMode),
			csvSafe(it.Kind),
			csvSafe(it.CallKind),
			csvSafe(it.Provider),
			csvSafe(derefTrim(it.Model)),
			csvSafe(derefTrim(it.ModelRef)),
			csvSafe(derefTrim(it.Sku)),
			csvSafe(derefTrim(it.UnitKind)),
			strconv.FormatInt(derefInt64(it.Quantity), 10),
			csvSafe(derefTrim(it.BotId)),
			csvSafe(derefTrim(it.ConversationId)),
			csvSafe(derefTrim(it.RunId)),
			csvSafe(derefTrim(it.RootRunId)),
			strconv.FormatInt(it.Tokens.InputTokens, 10),
			strconv.FormatInt(it.Tokens.UncachedInputTokens, 10),
			strconv.FormatInt(it.Tokens.CacheReadTokens, 10),
			strconv.FormatInt(it.Tokens.CacheWriteTokens, 10),
			strconv.FormatInt(it.Tokens.OutputTokens, 10),
			strconv.FormatInt(it.Tokens.ReasoningTokens, 10),
			strconv.FormatInt(it.Tokens.TotalTokens, 10),
			strconv.FormatInt(derefInt64(it.Tokens.EmbeddingTokens), 10),
			strconv.FormatInt(derefInt64(it.Seconds), 10),
			strconv.FormatInt(derefInt64(it.Bytes), 10),
			strconv.Itoa(it.LatencyMs),
			csvSafe(it.Outcome),
			strconv.FormatInt(it.ProviderCostMicros, 10),
			strconv.FormatInt(it.MarkupMicros, 10),
			strconv.FormatInt(it.BilledCostMicros, 10),
			strconv.FormatInt(it.EstimatedProviderCostMicros, 10),
			csvSafe(derefTrim(it.RateCardVersion)),
		})
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		httpx.FromError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="hugo-usage.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, flt.BotID, flt.RunID, "usage_export_csv_ok")
}

// CreateCheckout handles POST /api/v1/billing/checkout (billing:admin).
func (h *Handler) CreateCheckout(w http.ResponseWriter, r *http.Request, params gen.CreateCheckoutParams) {
	ctx, principal, ok := h.authorize(w, r, "createCheckout")
	if !ok {
		return
	}

	req := withIdempotencyHeader(r, ctx, params.IdempotencyKey)
	h.withIdempotency(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.handleCreateCheckout(w, r, principal)
	})).ServeHTTP(w, req)
}

func (h *Handler) handleCreateCheckout(w http.ResponseWriter, r *http.Request, principal enforcer.Principal) {
	ctx := r.Context()

	rawBody, err := readBoundedBody(r.Body, maxBillingBodyBytes)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get(httpx.HeaderIdempotencyKey))

	var reqBody gen.CreateCheckoutJSONRequestBody
	if err := json.Unmarshal(rawBody, &reqBody); err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/", Message: "request body must be valid JSON"})
		return
	}

	// Reject explicit cross-tenant account_id inside additionalProperties -> 404.
	if rawAcct, ok := reqBody.AdditionalProperties["account_id"].(string); ok {
		if target := strings.TrimSpace(rawAcct); target != "" && target != principal.AccountID && (principal.AccountSlug == "" || target != principal.AccountSlug) {
			enforcer.RejectCrossTenant(w, r, principal, authzObjBilling, authzActAdmin, h.auditRecorder, h.enforcer, h.logger)
			return
		}
	}

	// Enforce platform_managed vs tenant_byok billing separation: prepaid credit
	// checkout applies strictly to platform-managed HUGO Cloud credits.
	for _, k := range []string{"billing_mode", "hosted_by"} {
		if v, ok := reqBody.AdditionalProperties[k].(string); ok {
			norm, valid := normalizeHostedBy(v)
			if !valid || norm != ports.HostedByHugoCloud {
				httpx.FromError(w, r, &httpx.FieldError{
					Field:   "/" + k,
					Message: "prepaid credit checkout applies only to platform_managed (hugo_cloud) billing; BYOK and local usage are never billed by HUGO Cloud",
				})
				return
			}
		}
	}

	if reqBody.AmountMicros == nil || *reqBody.AmountMicros <= 0 {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/amount_micros", Message: "amount_micros must be a positive integer"})
		return
	}

	currency := defaultCurrency
	if reqBody.Currency != nil && strings.TrimSpace(*reqBody.Currency) != "" {
		currency = strings.ToLower(strings.TrimSpace(*reqBody.Currency))
	}
	if len(currency) != 3 || !isASCIIAlpha(currency) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/currency", Message: "currency must be a 3-letter ISO 4217 code"})
		return
	}

	successURL := derefTrim(reqBody.SuccessUrl)
	if successURL != "" && !isSafeRedirectURL(successURL) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/success_url", Message: "success_url must be a valid http or https URL"})
		return
	}
	cancelURL := derefTrim(reqBody.CancelUrl)
	if cancelURL != "" && !isSafeRedirectURL(cancelURL) {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/cancel_url", Message: "cancel_url must be a valid http or https URL"})
		return
	}

	var meta map[string]string
	if reqBody.Metadata != nil && len(*reqBody.Metadata) > 0 {
		meta = make(map[string]string, len(*reqBody.Metadata))
		for k, v := range *reqBody.Metadata {
			meta[k] = v
		}
	}

	session, err := h.billing.CreateCheckout(ctx, ports.BillingCheckoutRequest{
		AccountID:      principal.AccountID,
		AmountMicros:   *reqBody.AmountMicros,
		Currency:       currency,
		SuccessURL:     successURL,
		CancelURL:      cancelURL,
		IdempotencyKey: idemKey,
		Metadata:       meta,
	})
	if err != nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "checkout_error")
		httpx.FromError(w, r, err)
		return
	}

	resp := gen.CheckoutSession{
		Id:           session.ID,
		Url:          session.URL,
		AmountMicros: *reqBody.AmountMicros,
		Currency:     currency,
		Status:       "open",
	}
	if !session.ExpiresAt.IsZero() {
		exp := session.ExpiresAt.UTC()
		resp.ExpiresAt = &exp
	}

	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", "checkout_created")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

type invoiceCursor struct {
	PeriodEnd string `json:"period_end"`
	ID        string `json:"id"`
}

// ListInvoices handles GET /api/v1/billing/invoices (billing:read).
func (h *Handler) ListInvoices(w http.ResponseWriter, r *http.Request, _ gen.ListInvoicesParams) {
	ctx, principal, ok := h.authorize(w, r, "listInvoices")
	if !ok {
		return
	}

	page, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	q := h.store.DB().WithContext(ctx).
		Model(&storebilling.Invoice{}).
		Where("account_id = ?", principal.AccountID)

	if page.Cursor != "" {
		cur, decErr := httpx.DecodeCursorJSON[invoiceCursor](page.Cursor)
		if decErr != nil {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/cursor", Message: "invalid cursor"})
			return
		}
		curTime, tErr := time.Parse(time.RFC3339Nano, cur.PeriodEnd)
		if tErr != nil || strings.TrimSpace(cur.ID) == "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/cursor", Message: "invalid cursor"})
			return
		}
		q = q.Where("(period_end < ?) OR (period_end = ? AND id < ?)", curTime.UTC(), curTime.UTC(), cur.ID)
	}

	var rows []storebilling.Invoice
	if err := q.Order("period_end DESC, id DESC").Limit(page.Limit + 1).Find(&rows).Error; err != nil {
		httpx.FromError(w, r, err)
		return
	}

	var nextCursor string
	if len(rows) > page.Limit {
		rows = rows[:page.Limit]
		last := rows[len(rows)-1]
		if encoded, encErr := httpx.EncodeCursorJSON(invoiceCursor{
			PeriodEnd: last.PeriodEnd.UTC().Format(time.RFC3339Nano),
			ID:        strings.TrimSpace(last.ID),
		}); encErr == nil {
			nextCursor = encoded
		}
	}

	items := make([]gen.Invoice, 0, len(rows))
	for _, row := range rows {
		inv := gen.Invoice{
			Id:          strings.TrimSpace(row.ID),
			PeriodStart: row.PeriodStart.UTC(),
			PeriodEnd:   row.PeriodEnd.UTC(),
			TotalMicros: row.TotalMicros,
			Status:      strings.TrimSpace(row.Status),
		}
		if row.ProviderRef != nil && strings.TrimSpace(*row.ProviderRef) != "" {
			ref := strings.TrimSpace(*row.ProviderRef)
			inv.ProviderRef = &ref
		}
		items = append(items, inv)
	}

	if nextCursor != "" {
		httpx.WriteNextLink(w, r, nextCursor)
	}

	var resp gen.ListInvoices200JSONResponse
	resp.Body.Items = items
	if nextCursor != "" {
		nc := nextCursor
		resp.Body.NextCursor = &nc
	}
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", "invoices_list_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// ReceiveBillingWebhook handles POST /api/v1/billing/webhook (public,
// signature-authenticated by ports.Billing.VerifyWebhook).
func (h *Handler) ReceiveBillingWebhook(w http.ResponseWriter, r *http.Request, _ gen.ReceiveBillingWebhookParams) {
	ctx := r.Context()

	rawBody, err := readBoundedBody(r.Body, maxBillingBodyBytes)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	sig := strings.TrimSpace(r.Header.Get(HeaderHugoSignature))
	if sig == "" {
		sig = strings.TrimSpace(r.Header.Get(HeaderStripeSignature))
	}

	ev, err := h.billing.VerifyWebhook(ctx, ports.BillingWebhookRequest{
		Headers:   r.Header.Clone(),
		Signature: sig,
		Body:      rawBody,
	})
	if err != nil {
		if errors.Is(err, ports.ErrBadSignature) {
			h.logEvent(ctx, slog.LevelInfo, "", "", "", "webhook_bad_signature")
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("invalid webhook signature"))
			return
		}
		if errors.Is(err, ErrWebhookSecretUnavailable) {
			h.logEvent(ctx, slog.LevelError, "", "", "", "webhook_secret_unavailable")
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("webhook verification temporarily unavailable"))
			return
		}
		h.logEvent(ctx, slog.LevelWarn, "", "", "", "webhook_invalid_payload")
		httpx.FromError(w, r, err)
		return
	}

	eventID := strings.TrimSpace(ev.EventID)
	eventType := strings.TrimSpace(ev.Type)
	accountID := strings.TrimSpace(ev.AccountID)
	if eventID == "" || eventType == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/event_id", Message: "event_id and type are required"})
		return
	}

	if !isPaidCreditWebhookType(eventType) {
		resp := gen.BillingWebhookResult{
			Received:       true,
			EventId:        eventID,
			EventType:      eventType,
			Duplicate:      false,
			CreditedMicros: 0,
		}
		h.logEvent(ctx, slog.LevelInfo, accountID, "", "", "webhook_ignored")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	if accountID == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/account_id", Message: "account_id is required for credit webhook events"})
		return
	}
	if ev.AmountMicros <= 0 {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/amount_micros", Message: "amount_micros must be positive for paid credit events"})
		return
	}

	invoiceID := deterministicWebhookInvoiceID(accountID, eventID)
	occurredAt := ev.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = h.clock.Now().UTC()
	} else {
		occurredAt = occurredAt.UTC()
	}
	providerRef := firstNonEmpty(ev.ProviderRef, eventID)

	duplicate, nextBalance, err := h.applyWebhookCreditAtomic(ctx, accountID, invoiceID, providerRef, ev.AmountMicros, occurredAt)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, accountID, "", "", "webhook_apply_error")
		httpx.FromError(w, r, err)
		return
	}

	credited := ev.AmountMicros
	outcome := "webhook_credited"
	if duplicate {
		credited = 0
		outcome = "webhook_duplicate"
	}

	resp := gen.BillingWebhookResult{
		Received:       true,
		EventId:        eventID,
		EventType:      eventType,
		Duplicate:      duplicate,
		CreditedMicros: credited,
		BalanceMicros:  &nextBalance,
		InvoiceId:      &invoiceID,
	}
	h.logEvent(ctx, slog.LevelInfo, accountID, "", "", outcome)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) applyWebhookCreditAtomic(
	ctx context.Context,
	accountID string,
	invoiceID string,
	providerRef string,
	amountMicros int64,
	occurredAt time.Time,
) (duplicate bool, balanceMicros int64, err error) {
	if h.store.Dialect() == storebilling.DialectSQLite {
		h.webhookMu.Lock()
		defer h.webhookMu.Unlock()
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	now := h.clock.Now().UTC()

	err = h.store.DB().WithContext(acctCtx).Transaction(func(tx *gorm.DB) error {
		if h.store.Dialect() == storebilling.DialectPostgres {
			if rlsErr := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; rlsErr != nil {
				return rlsErr
			}
		}

		ref := providerRef
		inv := storebilling.Invoice{
			ID:          invoiceID,
			AccountID:   accountID,
			PeriodStart: occurredAt,
			PeriodEnd:   occurredAt,
			TotalMicros: amountMicros,
			ProviderRef: &ref,
			Status:      "paid",
		}
		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoNothing: true,
		}).Create(&inv)
		if res.Error != nil {
			return res.Error
		}

		if res.RowsAffected == 0 {
			duplicate = true
			var existing storebilling.CreditBalance
			qErr := tx.Where("account_id = ?", accountID).Take(&existing).Error
			if qErr != nil && !errors.Is(qErr, gorm.ErrRecordNotFound) {
				return qErr
			}
			balanceMicros = existing.BalanceMicros
			return nil
		}

		// New paid webhook event: ensure credit_balances row exists without
		// racing on concurrent first-topup webhooks across Postgres and SQLite.
		initRow := storebilling.CreditBalance{
			AccountID:      accountID,
			BalanceMicros:  0,
			ReservedMicros: 0,
			UpdatedAt:      now,
		}
		if cErr := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "account_id"}},
			DoNothing: true,
		}).Create(&initRow).Error; cErr != nil {
			return cErr
		}

		// Lock and re-select the guaranteed-present row before crediting.
		q := tx.Where("account_id = ?", accountID)
		if h.store.Dialect() == storebilling.DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var bal storebilling.CreditBalance
		if qErr := q.Take(&bal).Error; qErr != nil {
			return qErr
		}

		next := bal.BalanceMicros + amountMicros
		if next < bal.BalanceMicros {
			return fmt.Errorf("%w: credit balance overflow", ports.ErrInvalidInput)
		}
		if uErr := tx.Model(&storebilling.CreditBalance{}).
			Where("account_id = ?", accountID).
			Updates(map[string]any{
				"balance_micros": next,
				"updated_at":     now,
			}).Error; uErr != nil {
			return uErr
		}
		balanceMicros = next
		return nil
	})
	return duplicate, balanceMicros, err
}

// GetBillingBudget handles GET /api/v1/billing/budget (billing:read).
func (h *Handler) GetBillingBudget(w http.ResponseWriter, r *http.Request, params gen.GetBillingBudgetParams) {
	ctx, principal, ok := h.authorize(w, r, "getBillingBudget")
	if !ok {
		return
	}

	botID := derefTrim(params.BotId)
	if botID != "" {
		if !isValidULID(botID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a valid 26-character ULID"})
			return
		}
		if cross, cErr := h.isCrossTenantBot(ctx, principal.AccountID, botID); cErr != nil {
			httpx.FromError(w, r, cErr)
			return
		} else if cross {
			enforcer.RejectCrossTenant(w, r, principal, authzObjBilling, authzActRead, h.auditRecorder, h.enforcer, h.logger)
			return
		}
	}

	now := h.clock.Now().UTC()
	period, start, end := billingMonthWindow(now)
	spend, err := h.monthlyCloudSpend(ctx, principal.AccountID, botID, start, end)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	page, err := h.budgets.List(ctx, ports.ListOpts{Limit: 100})
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	items := make([]gen.UsageBudget, 0, len(page.Items))
	for _, b := range page.Items {
		items = append(items, budgetToGen(b))
	}

	resp := gen.BillingBudgetResponse{
		Period:                  period,
		MonthlyCloudSpendMicros: spend,
		Items:                   items,
	}
	if active, bErr := h.budgets.GetForScope(ctx, botID); bErr == nil {
		gb := budgetToGen(active)
		resp.Budget = &gb
	} else if !errors.Is(bErr, ports.ErrNotFound) {
		httpx.FromError(w, r, bErr)
		return
	}

	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, botID, "", "budget_get_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// PutBillingBudget handles PUT /api/v1/billing/budget (billing:admin).
func (h *Handler) PutBillingBudget(w http.ResponseWriter, r *http.Request, params gen.PutBillingBudgetParams) {
	ctx, principal, ok := h.authorize(w, r, "putBillingBudget")
	if !ok {
		return
	}

	req := withIdempotencyHeader(r, ctx, params.IdempotencyKey)
	h.withIdempotency(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.handlePutBillingBudget(w, r, principal)
	})).ServeHTTP(w, req)
}

func (h *Handler) handlePutBillingBudget(w http.ResponseWriter, r *http.Request, principal enforcer.Principal) {
	ctx := r.Context()

	rawBody, err := readBoundedBody(r.Body, maxBillingBodyBytes)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	var reqBody gen.PutBillingBudgetJSONRequestBody
	if err := json.Unmarshal(rawBody, &reqBody); err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/", Message: "request body must be valid JSON"})
		return
	}

	botID := derefTrim(reqBody.BotId)
	if botID != "" {
		if !isValidULID(botID) {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a valid 26-character ULID"})
			return
		}
		if cross, cErr := h.isCrossTenantBot(ctx, principal.AccountID, botID); cErr != nil {
			httpx.FromError(w, r, cErr)
			return
		} else if cross {
			enforcer.RejectCrossTenant(w, r, principal, authzObjBilling, authzActAdmin, h.auditRecorder, h.enforcer, h.logger)
			return
		}
	}

	if reqBody.MonthlyLimitMicros < 0 {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/monthly_limit_micros", Message: "monthly_limit_micros must be >= 0"})
		return
	}

	thresholdPct := 80
	if reqBody.AlertThresholdPct != nil {
		thresholdPct = *reqBody.AlertThresholdPct
	}
	if thresholdPct < 1 || thresholdPct > 100 {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/alert_threshold_pct", Message: "alert_threshold_pct must be between 1 and 100"})
		return
	}

	hardStop := false
	if reqBody.HardStopEnabled != nil {
		hardStop = *reqBody.HardStopEnabled
	}

	var baseVersion int64
	if reqBody.BaseVersion != nil {
		baseVersion = *reqBody.BaseVersion
	} else if reqBody.Version != nil {
		baseVersion = *reqBody.Version
	}
	if baseVersion < 0 {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/base_version", Message: "base_version must be >= 0"})
		return
	}

	updatedBy := budgetUpdatedByID(principal)

	saved, err := h.budgets.PutIfVersion(ctx, ports.UsageBudget{
		AccountID:          principal.AccountID,
		BotID:              botID,
		MonthlyLimitMicros: reqBody.MonthlyLimitMicros,
		AlertThresholdPct:  thresholdPct,
		HardStopEnabled:    hardStop,
		UpdatedBy:          updatedBy,
	}, baseVersion)
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			h.logEvent(ctx, slog.LevelInfo, principal.AccountID, botID, "", "budget_version_conflict")
		}
		httpx.FromError(w, r, err)
		return
	}

	// Evaluate current-month hugo_cloud spend immediately against the newly
	// saved budget so lowering a cap below existing spend (or saving an explicit
	// $0 cap) fires usage.budget.threshold / usage.budget.exceeded right away.
	h.evaluateSavedBudget(ctx, principal.AccountID, saved)

	// Re-fetch so last_alert_period reflects any threshold emission above.
	if refreshed, rErr := h.budgets.Get(ctx, saved.ID); rErr == nil {
		saved = refreshed
	}

	resp := budgetToGen(saved)
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, botID, "", "budget_put_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

func budgetUpdatedByID(p enforcer.Principal) string {
	id := strings.TrimSpace(p.UserID)
	if id == "" {
		subj := strings.TrimSpace(p.Subject)
		if _, after, ok := strings.Cut(subj, ":"); ok {
			id = strings.TrimSpace(after)
		} else {
			id = subj
		}
	}
	if len(id) > 26 {
		id = id[:26]
	}
	return id
}

func (h *Handler) evaluateSavedBudget(ctx context.Context, accountID string, b ports.UsageBudget) {
	if b.MonthlyLimitMicros < 0 {
		return
	}
	now := h.clock.Now().UTC()
	period, start, end := billingMonthWindow(now)
	spend, err := h.monthlyCloudSpend(ctx, accountID, b.BotID, start, end)
	if err != nil {
		return
	}

	var thresholdCrossed, exceeded bool
	if b.MonthlyLimitMicros == 0 {
		// Match internal/billing/meter/budget.go: an explicit $0 monthly cap is
		// immediately exceeded (and only crosses the alert threshold when spend > 0,
		// avoiding divide-by-zero and spurious threshold alerts at $0 spend).
		thresholdCrossed = spend > 0
		exceeded = spend >= 0
	} else {
		if spend <= 0 {
			return
		}
		thresholdCrossed = crossesThreshold(spend, b.MonthlyLimitMicros, b.AlertThresholdPct)
		exceeded = spend >= b.MonthlyLimitMicros
	}

	if thresholdCrossed {
		if won, mErr := h.budgets.MarkAlertSent(ctx, b.ID, period); mErr == nil && won {
			h.emitBudgetEvent(ctx, ports.BudgetEvent{
				Kind:               ports.BudgetEventThreshold,
				AccountID:          accountID,
				BudgetID:           b.ID,
				BotID:              b.BotID,
				Period:             period,
				MonthlySpendMicros: spend,
				LimitMicros:        b.MonthlyLimitMicros,
				AlertThresholdPct:  b.AlertThresholdPct,
				HardStopEnabled:    b.HardStopEnabled,
				At:                 now,
			})
		}
	}
	if exceeded {
		h.emitBudgetEvent(ctx, ports.BudgetEvent{
			Kind:               ports.BudgetEventExceeded,
			AccountID:          accountID,
			BudgetID:           b.ID,
			BotID:              b.BotID,
			Period:             period,
			MonthlySpendMicros: spend,
			LimitMicros:        b.MonthlyLimitMicros,
			AlertThresholdPct:  b.AlertThresholdPct,
			HardStopEnabled:    b.HardStopEnabled,
			At:                 now,
		})
	}
}

// NewBudgetEventBusSink returns a ports.BudgetEventSink that encodes each
// usage.budget.threshold / usage.budget.exceeded event into a canonical
// AsyncAPI gen.EventEnvelope and publishes it onto bus (and optionally forwards
// to next). Passing this sink to meter.WithBudgetEvents(sink, nil) ensures
// every shared billing.meter instance emits valid AsyncAPI envelopes.
func NewBudgetEventBusSink(bus ports.Bus, next ports.BudgetEventSink, serviceName string) ports.BudgetEventSink {
	if bus == nil && next == nil {
		return nil
	}
	svc := strings.TrimSpace(serviceName)
	if svc == "" {
		svc = "hugo-cloud"
	}
	return &budgetEventBusSink{
		bus:         bus,
		next:        next,
		serviceName: svc,
	}
}

type budgetEventBusSink struct {
	bus         ports.Bus
	next        ports.BudgetEventSink
	serviceName string
}

func (s *budgetEventBusSink) OnBudgetEvent(ctx context.Context, evt ports.BudgetEvent) error {
	var firstErr error
	if s.next != nil {
		if err := s.next.OnBudgetEvent(ctx, evt); err != nil {
			firstErr = err
		}
	}
	if s.bus == nil {
		return firstErr
	}

	var topic string
	var typedEvent gen.HugoEvent
	if evt.Kind == ports.BudgetEventThreshold {
		topic = topicUsageBudgetThresh
		typedEvent = gen.UsageBudgetThresholdEvent{
			BudgetID:     evt.BudgetID,
			BotID:        evt.BotID,
			Period:       evt.Period,
			SpendMicros:  evt.MonthlySpendMicros,
			LimitMicros:  evt.LimitMicros,
			ThresholdPct: int64(evt.AlertThresholdPct),
		}
	} else {
		topic = topicUsageBudgetExceeded
		typedEvent = gen.UsageBudgetExceededEvent{
			BudgetID:        evt.BudgetID,
			BotID:           evt.BotID,
			Period:          evt.Period,
			SpendMicros:     evt.MonthlySpendMicros,
			LimitMicros:     evt.LimitMicros,
			HardStopEnabled: evt.HardStopEnabled,
		}
	}

	payload, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
		Type:      typedEvent.Type(),
		AccountID: evt.AccountID,
		DeviceID:  s.serviceName,
		Seq:       1,
		Fence:     1,
		At:        evt.At.UTC(),
		BotID:     evt.BotID,
	}, typedEvent)
	if err != nil {
		if firstErr == nil {
			firstErr = err
		}
		return firstErr
	}
	if err := s.bus.Publish(ports.WithAccount(ctx, evt.AccountID), topic, payload); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (h *Handler) emitBudgetEvent(ctx context.Context, evt ports.BudgetEvent) {
	if h.instruments != nil {
		label := "threshold"
		if evt.Kind == ports.BudgetEventExceeded {
			label = "exceeded"
		}
		h.instruments.BillingBudgetEvents.Add(
			ctx,
			1,
			attribute.String("event", label),
			attribute.Bool("hard_stop", evt.HardStopEnabled),
		)
	}
	if sink := NewBudgetEventBusSink(h.bus, h.budgetSink, h.serviceName); sink != nil {
		_ = sink.OnBudgetEvent(ctx, evt)
	}
}

// ListPriceList handles GET /api/v1/billing/price-list (billing:read).
func (h *Handler) ListPriceList(w http.ResponseWriter, r *http.Request, params gen.ListPriceListParams) {
	ctx, principal, ok := h.authorize(w, r, "listPriceList")
	if !ok {
		return
	}

	var skuFilter ports.UsageKind
	if params.SkuKind != nil && strings.TrimSpace(string(*params.SkuKind)) != "" {
		skuFilter = ports.UsageKind(strings.TrimSpace(string(*params.SkuKind)))
		if !skuFilter.Valid() {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/sku_kind", Message: fmt.Sprintf("invalid sku_kind %q", skuFilter)})
			return
		}
	}
	providerFilter := strings.ToLower(derefTrim(params.Provider))
	includeDisabled := params.IncludeDisabled != nil && *params.IncludeDisabled

	entries, err := h.priceCatalog.ListPrices(ctx)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	now := h.clock.Now().UTC()
	items := make([]gen.PriceListEntry, 0, len(entries))
	for _, e := range entries {
		if !includeDisabled && !e.ActiveAt(now) {
			continue
		}
		if skuFilter != "" && e.SKUKind != skuFilter {
			continue
		}
		if providerFilter != "" && strings.ToLower(strings.TrimSpace(e.Provider)) != providerFilter {
			continue
		}
		items = append(items, priceEntryToGen(e))
	}

	var resp gen.ListPriceList200JSONResponse
	resp.Body.Items = items
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", "price_list_ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp.Body)
}

// authorize enforces authentication, cross-tenant 404 isolation, and Casbin
// authorization (zero role checks in code) for every protected billing route.
func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, opID string) (context.Context, enforcer.Principal, bool) {
	ctx := r.Context()
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	if !hasPrincipal || strings.TrimSpace(principal.AccountID) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return ctx, enforcer.Principal{}, false
	}

	reqAuthz, found := gen.OperationAuthzTable[opID]
	obj := authzObjBilling
	act := authzActRead
	if found {
		obj = reqAuthz.Obj
		act = reqAuthz.Act
	}

	// Cross-tenant account header or query selector -> 404 (no existence leak).
	if target := strings.TrimSpace(r.Header.Get(enforcer.HeaderTargetAccount)); target != "" {
		if target != principal.AccountID && (principal.AccountSlug == "" || target != principal.AccountSlug) {
			enforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditRecorder, h.enforcer, h.logger)
			return ctx, enforcer.Principal{}, false
		}
	}
	for _, qk := range []string{"account_id", "account"} {
		if target := strings.TrimSpace(r.URL.Query().Get(qk)); target != "" {
			if target != principal.AccountID && (principal.AccountSlug == "" || target != principal.AccountSlug) {
				enforcer.RejectCrossTenant(w, r, principal, obj, act, h.auditRecorder, h.enforcer, h.logger)
				return ctx, enforcer.Principal{}, false
			}
		}
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	if h.enforcer == nil {
		h.logEvent(acctCtx, slog.LevelWarn, principal.AccountID, "", "", "authz_enforcer_missing")
		httpx.ErrorContext(w, acctCtx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return acctCtx, principal, false
	}

	allowed, err := h.enforcer.Enforce(acctCtx, principal.Subject, principal.Domain(), obj, act)
	if err != nil {
		h.logEvent(acctCtx, slog.LevelError, principal.AccountID, "", "", "authz_error")
		httpx.FromError(w, r, err)
		return acctCtx, principal, false
	}
	if !allowed {
		h.logEvent(acctCtx, slog.LevelWarn, principal.AccountID, "", "", "forbidden")
		httpx.ErrorContext(w, acctCtx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return acctCtx, principal, false
	}
	return acctCtx, principal, true
}

func (h *Handler) loadCreditBalance(ctx context.Context, accountID string) (storebilling.CreditBalance, *time.Time, error) {
	var bal storebilling.CreditBalance
	err := h.store.DB().WithContext(ctx).Where("account_id = ?", accountID).Take(&bal).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return storebilling.CreditBalance{AccountID: accountID}, nil, nil
	}
	if err != nil {
		return storebilling.CreditBalance{}, nil, err
	}
	var updatedAt *time.Time
	if !bal.UpdatedAt.IsZero() {
		t := bal.UpdatedAt.UTC()
		updatedAt = &t
	}
	return bal, updatedAt, nil
}

func (h *Handler) monthlyCloudSpend(ctx context.Context, accountID, botID string, start, end time.Time) (int64, error) {
	q := h.store.DB().WithContext(ctx).
		Table("usage_ledger").
		Select("COALESCE(SUM(CASE WHEN billed_cost_micros > 0 THEN billed_cost_micros ELSE cost_micros END), 0)").
		Where("account_id = ? AND hosted_by = ? AND at >= ? AND at < ?",
			accountID, string(ports.HostedByHugoCloud), start.UTC(), end.UTC())
	if botID != "" {
		q = q.Where("bot_id = ?", botID)
	}
	var total int64
	if err := q.Scan(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

func (h *Handler) queryUsagePage(
	ctx context.Context,
	accountID string,
	flt usageFilter,
	cursor string,
	limit int,
) ([]gen.RunUsageItem, string, error) {
	q := h.store.DB().WithContext(ctx).
		Model(&meter.UsageLedgerRow{}).
		Where("account_id = ?", accountID)

	if flt.HostedBy != "" {
		q = q.Where("hosted_by = ?", string(flt.HostedBy))
	}
	if flt.Kind != "" {
		q = q.Where("kind = ?", string(flt.Kind))
	}
	if flt.CallKind != "" {
		q = q.Where("call_kind = ?", string(flt.CallKind))
	}
	if flt.Provider != "" {
		q = q.Where("provider = ?", flt.Provider)
	}
	if flt.Model != "" {
		q = q.Where("model = ?", flt.Model)
	}
	if flt.SKU != "" {
		q = q.Where("sku = ?", flt.SKU)
	}
	if flt.BotID != "" {
		q = q.Where("bot_id = ?", flt.BotID)
	}
	if flt.RunID != "" {
		q = q.Where("run_id = ?", flt.RunID)
	}
	if flt.RootRunID != "" {
		q = q.Where("root_run_id = ?", flt.RootRunID)
	}
	if flt.From != nil && !flt.From.IsZero() {
		q = q.Where("at >= ?", flt.From.UTC())
	}
	if flt.To != nil && !flt.To.IsZero() {
		q = q.Where("at < ?", flt.To.UTC())
	}

	if cursor != "" {
		cur, err := httpx.DecodeCursorJSON[usageCursor](cursor)
		if err != nil {
			return nil, "", &httpx.FieldError{Field: "/cursor", Message: "invalid cursor"}
		}
		curTime, tErr := time.Parse(time.RFC3339Nano, cur.At)
		if tErr != nil || strings.TrimSpace(cur.ID) == "" {
			return nil, "", &httpx.FieldError{Field: "/cursor", Message: "invalid cursor"}
		}
		q = q.Where("(at < ?) OR (at = ? AND id < ?)", curTime.UTC(), curTime.UTC(), cur.ID)
	}

	var rows []meter.UsageLedgerRow
	if err := q.Order("at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		if encoded, err := httpx.EncodeCursorJSON(usageCursor{
			At: last.At.UTC().Format(time.RFC3339Nano),
			ID: strings.TrimSpace(last.ID),
		}); err == nil {
			nextCursor = encoded
		}
	}

	items := make([]gen.RunUsageItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, usageRowToGen(row))
	}
	return items, nextCursor, nil
}

// isCrossTenantBot checks whether botID belongs to another account across
// usage_budgets, usage_ledger, and bots (when present). Any store query error
// fails closed rather than silently returning false.
func (h *Handler) isCrossTenantBot(ctx context.Context, accountID, botID string) (bool, error) {
	if botID == "" {
		return false, nil
	}
	var count int64
	if err := h.store.DB().WithContext(ctx).
		Table("usage_budgets").
		Where("bot_id = ? AND account_id <> ?", botID, accountID).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if err := h.store.DB().WithContext(ctx).
		Table("usage_ledger").
		Where("bot_id = ? AND account_id <> ?", botID, accountID).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if h.store.DB().Migrator().HasTable("bots") {
		var botCount int64
		if err := h.store.DB().WithContext(ctx).
			Table("bots").
			Where("id = ? AND account_id <> ?", botID, accountID).
			Count(&botCount).Error; err != nil {
			return false, err
		}
		if botCount > 0 {
			return true, nil
		}
	}
	return false, nil
}

// isCrossTenantRun checks whether runID (or rootRunID) belongs to another
// account across usage_ledger and runs (when present). Fails closed on error.
func (h *Handler) isCrossTenantRun(ctx context.Context, accountID, runID string, checkRoot bool) (bool, error) {
	if runID == "" {
		return false, nil
	}
	var count int64
	q := h.store.DB().WithContext(ctx).Table("usage_ledger")
	if checkRoot {
		q = q.Where("(root_run_id = ? OR run_id = ?) AND account_id <> ?", runID, runID, accountID)
	} else {
		q = q.Where("run_id = ? AND account_id <> ?", runID, accountID)
	}
	if err := q.Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if h.store.DB().Migrator().HasTable("runs") {
		var runCount int64
		if err := h.store.DB().WithContext(ctx).
			Table("runs").
			Where("id = ? AND account_id <> ?", runID, accountID).
			Count(&runCount).Error; err != nil {
			return false, err
		}
		if runCount > 0 {
			return true, nil
		}
	}
	return false, nil
}

// isCrossTenantUsageFilter validates bot_id, run_id, and root_run_id filters
// against cross-tenant ownership, failing closed on any database error.
func (h *Handler) isCrossTenantUsageFilter(ctx context.Context, accountID, botID, runID, rootRunID string) (bool, error) {
	if botID != "" {
		cross, err := h.isCrossTenantBot(ctx, accountID, botID)
		if err != nil || cross {
			return cross, err
		}
	}
	if runID != "" {
		cross, err := h.isCrossTenantRun(ctx, accountID, runID, false)
		if err != nil || cross {
			return cross, err
		}
	}
	if rootRunID != "" {
		cross, err := h.isCrossTenantRun(ctx, accountID, rootRunID, true)
		if err != nil || cross {
			return cross, err
		}
	}
	return false, nil
}

func (h *Handler) withIdempotency(next http.Handler) http.Handler {
	if h.idempotency == nil {
		return next
	}
	return h.idempotency.Middleware(next)
}

func withIdempotencyHeader(r *http.Request, ctx context.Context, paramKey *string) *http.Request {
	req := r.WithContext(ctx)
	if req.Header.Get(httpx.HeaderIdempotencyKey) == "" && paramKey != nil && *paramKey != "" {
		req = r.Clone(ctx)
		req.Header.Set(httpx.HeaderIdempotencyKey, *paramKey)
	}
	return req
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string) {
	if h.logger == nil {
		return
	}
	traceID, spanID := traceSpanIDs(ctx)
	h.logger.Log(ctx, level, "infer.infer_credits",
		slog.String("ts", h.clock.Now().UTC().Format(time.RFC3339Nano)),
		slog.String("service", h.serviceName),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.Commit()),
		slog.String("trace_id", traceID),
		slog.String("span_id", spanID),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func parseUsageFilter(
	hostedRaw, modeRaw string,
	kindRaw, callKindRaw string,
	provider, model, sku string,
	botID, runID, rootRunID string,
	from, to *time.Time,
) (usageFilter, error) {
	var flt usageFilter

	var hNorm, mNorm ports.HostedBy
	if strings.TrimSpace(hostedRaw) != "" {
		v, ok := normalizeHostedBy(hostedRaw)
		if !ok {
			return flt, &httpx.FieldError{Field: "/hosted_by", Message: fmt.Sprintf("invalid hosted_by %q", hostedRaw)}
		}
		hNorm = v
	}
	if strings.TrimSpace(modeRaw) != "" {
		v, ok := normalizeHostedBy(modeRaw)
		if !ok {
			return flt, &httpx.FieldError{Field: "/billing_mode", Message: fmt.Sprintf("invalid billing_mode %q", modeRaw)}
		}
		mNorm = v
	}
	if hNorm != "" && mNorm != "" && hNorm != mNorm {
		return flt, &httpx.FieldError{Field: "/billing_mode", Message: "hosted_by and billing_mode disagree"}
	}
	if hNorm != "" {
		flt.HostedBy = hNorm
	} else if mNorm != "" {
		flt.HostedBy = mNorm
	}

	if kindRaw != "" {
		k := ports.UsageKind(kindRaw)
		if !k.Valid() {
			return flt, &httpx.FieldError{Field: "/kind", Message: fmt.Sprintf("invalid kind %q", kindRaw)}
		}
		flt.Kind = k
	}
	if callKindRaw != "" {
		ck := ports.CallKind(callKindRaw)
		if !ck.Valid() {
			return flt, &httpx.FieldError{Field: "/call_kind", Message: fmt.Sprintf("invalid call_kind %q", callKindRaw)}
		}
		flt.CallKind = ck
	}
	if botID != "" && !isValidULID(botID) {
		return flt, &httpx.FieldError{Field: "/bot_id", Message: "bot_id must be a valid 26-character ULID"}
	}
	if runID != "" && !isValidULID(runID) {
		return flt, &httpx.FieldError{Field: "/run_id", Message: "run_id must be a valid 26-character ULID"}
	}
	if rootRunID != "" && !isValidULID(rootRunID) {
		return flt, &httpx.FieldError{Field: "/root_run_id", Message: "root_run_id must be a valid 26-character ULID"}
	}
	if from != nil && to != nil && !from.IsZero() && !to.IsZero() && !to.After(*from) {
		return flt, &httpx.FieldError{Field: "/to", Message: "to must be after from"}
	}

	flt.Provider = provider
	flt.Model = model
	flt.SKU = sku
	flt.BotID = botID
	flt.RunID = runID
	flt.RootRunID = rootRunID
	flt.From = from
	flt.To = to
	return flt, nil
}

func normalizeHostedBy(raw string) (ports.HostedBy, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "hugo_cloud", "platform_managed":
		return ports.HostedByHugoCloud, true
	case "byok", "tenant_byok":
		return ports.HostedByBYOK, true
	case "local":
		return ports.HostedByLocal, true
	case "platform_included":
		return ports.HostedByPlatformIncluded, true
	default:
		return "", false
	}
}

func isPaidCreditWebhookType(eventType string) bool {
	switch strings.ToLower(strings.TrimSpace(eventType)) {
	case "checkout.session.completed", "invoice.paid", "payment_intent.succeeded", "credit.topup.completed":
		return true
	default:
		return false
	}
}

// deterministicWebhookInvoiceID derives a canonical 26-character Crockford
// Base32 ULID from (accountID, eventID) so concurrent webhook deliveries clash
// on invoices(id) PK and credit the balance strictly once.
func deterministicWebhookInvoiceID(accountID, eventID string) string {
	sum := sha256.Sum256([]byte("billing-webhook-v1|" + accountID + "|" + eventID))
	var out [ulidLength]byte
	// Pack 130 bits (26 * 5) from the 256-bit SHA-256 digest into Crockford Base32.
	for i := 0; i < ulidLength; i++ {
		bitOffset := i * 5
		byteIdx := bitOffset / 8
		bitShift := bitOffset % 8
		val := uint16(sum[byteIdx]) << 8
		if byteIdx+1 < len(sum) {
			val |= uint16(sum[byteIdx+1])
		}
		idx := (val >> (16 - 5 - bitShift)) & 0x1F
		out[i] = ulidAlphabet[idx]
	}
	return string(out[:])
}

func usageRowToGen(row meter.UsageLedgerRow) gen.RunUsageItem {
	var inTok, outTok int64
	if row.InputTokens != nil {
		inTok = *row.InputTokens
	}
	if row.OutputTokens != nil {
		outTok = *row.OutputTokens
	}
	toks := gen.UsageTokenCounts{
		InputTokens:         inTok,
		UncachedInputTokens: row.UncachedInputTokens,
		CacheReadTokens:     row.CacheReadTokens,
		CacheWriteTokens:    row.CacheWriteTokens,
		OutputTokens:        outTok,
		ReasoningTokens:     row.ReasoningTokens,
		TotalTokens:         row.TotalTokens,
	}
	if row.EmbeddingTokens > 0 {
		v := row.EmbeddingTokens
		toks.EmbeddingTokens = &v
	}

	hb := strings.TrimSpace(row.HostedBy)
	if hb == "" {
		hb = string(ports.HostedByHugoCloud)
	}
	billed := row.BilledCostMicros
	if ports.HostedBy(hb) == ports.HostedByHugoCloud && billed == 0 && row.CostMicros > 0 {
		billed = row.CostMicros
	}
	if ports.HostedBy(hb) != ports.HostedByHugoCloud {
		billed = 0
	}

	out := gen.RunUsageItem{
		Id:                          strings.TrimSpace(row.ID),
		At:                          row.At.UTC(),
		Kind:                        strings.TrimSpace(row.Kind),
		CallKind:                    strings.TrimSpace(row.CallKind),
		HostedBy:                    hb,
		BillingMode:                 hb,
		Provider:                    strings.TrimSpace(row.Provider),
		Tokens:                      toks,
		LatencyMs:                   row.LatencyMS,
		Outcome:                     strings.TrimSpace(row.Outcome),
		ProviderCostMicros:          row.ProviderCostMicros,
		MarkupMicros:                row.MarkupMicros,
		BilledCostMicros:            billed,
		EstimatedProviderCostMicros: row.EstimatedProviderCostMicros,
	}
	if s := derefTrim(row.Model); s != "" {
		out.Model = &s
	}
	if s := derefTrim(row.ModelRef); s != "" {
		out.ModelRef = &s
	}
	if s := derefTrim(row.SKU); s != "" {
		out.Sku = &s
	}
	if s := strings.TrimSpace(row.UnitKind); s != "" {
		out.UnitKind = &s
	}
	if row.Quantity > 0 {
		q := row.Quantity
		out.Quantity = &q
	}
	if s := derefTrim(row.BotID); s != "" {
		out.BotId = &s
	}
	if s := derefTrim(row.ConversationID); s != "" {
		out.ConversationId = &s
	}
	if s := derefTrim(row.RunID); s != "" {
		out.RunId = &s
	}
	if s := derefTrim(row.RootRunID); s != "" {
		out.RootRunId = &s
	}
	if row.StepIndex != nil {
		si := *row.StepIndex
		out.StepIndex = &si
	}
	if s := derefTrim(row.SelectionID); s != "" {
		out.SelectionId = &s
	}
	if row.Seconds != nil && *row.Seconds > 0 {
		v := *row.Seconds
		out.Seconds = &v
	}
	if row.Bytes > 0 {
		v := row.Bytes
		out.Bytes = &v
	}
	if row.AudioInputSeconds > 0 {
		v := row.AudioInputSeconds
		out.AudioInputSeconds = &v
	}
	if row.AudioOutputSeconds > 0 {
		v := row.AudioOutputSeconds
		out.AudioOutputSeconds = &v
	}
	if row.ImageCount > 0 {
		v := row.ImageCount
		out.ImageCount = &v
	}
	if s := strings.TrimSpace(row.RateCardVersion); s != "" {
		out.RateCardVersion = &s
	}
	return out
}

func tokenCountsToGen(t ports.TokenCounts) gen.UsageTokenCounts {
	out := gen.UsageTokenCounts{
		InputTokens:         t.InputTokens,
		UncachedInputTokens: t.UncachedInputTokens,
		CacheReadTokens:     t.CacheReadTokens,
		CacheWriteTokens:    t.CacheWriteTokens,
		OutputTokens:        t.OutputTokens,
		ReasoningTokens:     t.ReasoningTokens,
		TotalTokens:         t.TotalTokens,
	}
	if t.EmbeddingTokens > 0 {
		v := t.EmbeddingTokens
		out.EmbeddingTokens = &v
	}
	return out
}

func budgetToGen(b ports.UsageBudget) gen.UsageBudget {
	out := gen.UsageBudget{
		Id:                 strings.TrimSpace(b.ID),
		MonthlyLimitMicros: b.MonthlyLimitMicros,
		AlertThresholdPct:  b.AlertThresholdPct,
		HardStopEnabled:    b.HardStopEnabled,
		Version:            b.Version,
		UpdatedAt:          b.UpdatedAt.UTC(),
		CreatedAt:          b.CreatedAt.UTC(),
	}
	if s := strings.TrimSpace(b.BotID); s != "" {
		out.BotId = &s
	}
	if s := strings.TrimSpace(b.LastAlertPeriod); s != "" {
		out.LastAlertPeriod = &s
	}
	return out
}

func priceEntryToGen(e ports.PriceEntry) gen.PriceListEntry {
	out := gen.PriceListEntry{
		Model:                   e.Model,
		SkuKind:                 gen.PriceListEntrySkuKind(e.SKUKind),
		Provider:                e.Provider,
		UpstreamModel:           e.UpstreamModel,
		UnitKind:                gen.PriceListEntryUnitKind(e.UnitKind),
		UnitPriceMicros:         e.UnitPriceMicros,
		InputPerMtokMicros:      e.InputPerMTokMicros,
		OutputPerMtokMicros:     e.OutputPerMTokMicros,
		CacheReadPerMtokMicros:  e.CacheReadPerMTokMicros,
		CacheWritePerMtokMicros: e.CacheWritePerMTokMicros,
		ReasoningPerMtokMicros:  e.ReasoningPerMTokMicros,
		EmbeddingPerMtokMicros:  e.EmbeddingPerMTokMicros,
		AudioInPerMinMicros:     e.AudioInPerMinMicros,
		AudioOutPerMinMicros:    e.AudioOutPerMinMicros,
		ImagePerUnitMicros:      e.ImagePerUnitMicros,
		MarkupBps:               e.MarkupBPS,
		RateCardVersion:         e.RateCardVersion,
		Enabled:                 e.Enabled,
	}
	if !e.EffectiveFrom.IsZero() {
		out.EffectiveFrom = e.EffectiveFrom.UTC()
	}
	if e.EffectiveTo != nil && !e.EffectiveTo.IsZero() {
		t := e.EffectiveTo.UTC()
		out.EffectiveTo = &t
	}
	return out
}

func billingMonthWindow(at time.Time) (string, time.Time, time.Time) {
	u := at.UTC()
	start := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	return start.Format("2006-01"), start, end
}

func crossesThreshold(spend, limit int64, pct int) bool {
	if limit <= 0 || pct <= 0 || spend <= 0 {
		return false
	}
	lhs := new(big.Int).Mul(big.NewInt(spend), big.NewInt(100))
	rhs := new(big.Int).Mul(big.NewInt(limit), big.NewInt(int64(pct)))
	return lhs.Cmp(rhs) >= 0
}

func readBoundedBody(body io.ReadCloser, maxBytes int64) ([]byte, error) {
	if body == nil {
		return nil, &httpx.FieldError{Field: "/", Message: "request body is required"}
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, &httpx.FieldError{Field: "/", Message: "request body too large"}
	}
	return data, nil
}

func isValidULID(s string) bool {
	if len(s) != ulidLength {
		return false
	}
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(ulidAlphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}

func isASCIIAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return len(s) > 0
}

func isSafeRedirectURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

// csvSafe neutralizes spreadsheet formula injection on string cells.
func csvSafe(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}

func derefTrim(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// memoryIdempotencyRepo provides a safe in-memory fallback when callers
// construct Handler directly without injecting an IdempotencyRepo.
type memoryIdempotencyRepo struct {
	mu      sync.RWMutex
	records map[string]map[string]httpx.IdempotencyRecord
}

func newMemoryIdempotencyRepo() *memoryIdempotencyRepo {
	return &memoryIdempotencyRepo{
		records: make(map[string]map[string]httpx.IdempotencyRecord),
	}
}

func (m *memoryIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return httpx.IdempotencyRecord{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.records[acct][id]
	if !ok {
		return httpx.IdempotencyRecord{}, ports.ErrNotFound
	}
	return httpx.CloneIdempotencyRecord(rec), nil
}

func (m *memoryIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	bucket := m.records[acct]
	ids := make([]string, 0, len(bucket))
	for id := range bucket {
		if opts.Cursor != "" && id <= opts.Cursor {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	var next string
	if len(ids) > limit {
		ids = ids[:limit]
		next = ids[len(ids)-1]
	}
	items := make([]httpx.IdempotencyRecord, 0, len(ids))
	for _, id := range ids {
		items = append(items, httpx.CloneIdempotencyRecord(bucket[id]))
	}
	return ports.Page[httpx.IdempotencyRecord]{Items: items, NextCursor: next}, nil
}

func (m *memoryIdempotencyRepo) Put(ctx context.Context, item httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket := m.records[acct]
	if bucket == nil {
		bucket = make(map[string]httpx.IdempotencyRecord)
		m.records[acct] = bucket
	}
	bucket[item.ID] = httpx.CloneIdempotencyRecord(item)
	return nil
}

func (m *memoryIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bucket := m.records[acct]
	if _, ok := bucket[id]; !ok {
		return ports.ErrNotFound
	}
	delete(bucket, id)
	return nil
}

func billingWebhookFallbackRefs(cfg app.Config) []string {
	envLower := strings.ToLower(strings.TrimSpace(cfg.Env))
	if envLower == "local" {
		return nil
	}
	var refs []string
	seen := make(map[string]struct{}, 4)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		if _, dup := seen[ref]; dup {
			return
		}
		seen[ref] = struct{}{}
		refs = append(refs, ref)
	}
	proj := strings.TrimSpace(cfg.GCPProject)
	if sid := strings.TrimSpace(cfg.SecretIDs["BILLING_WEBHOOK_SECRET"]); sid != "" {
		addRef(DefaultWebhookSecretGSMRef)
		addRef("gsm:" + sid)
		if proj != "" {
			addRef("gsm:projects/" + proj + "/secrets/" + sid + "/versions/latest")
		}
		return refs
	}
	if proj != "" && envLower != "" && envLower != "test" {
		addRef("gsm:" + DefaultWebhookSecretGSMID)
		addRef("gsm:projects/" + proj + "/secrets/" + DefaultWebhookSecretGSMID + "/versions/latest")
	}
	return refs
}

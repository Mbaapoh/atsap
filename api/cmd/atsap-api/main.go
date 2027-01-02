// Command atsap-api is telephony-core's composition root: it wires
// config, Postgres, NATS, and the Asterisk ACL together into a running
// CallService, per LLD-01 §2's package layout and task 9.2. This is the
// one place in the module allowed to import both the ACL adapters and
// their concrete infrastructure drivers directly — everywhere else
// depends on ports, never on acl or a specific driver
// (docs/hld/01-architecture.md §1.2).
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	pbxports "atsap-api/internal/pbx/ports"

	connectrpc "connectrpc.com/connect"
	natsgo "github.com/nats-io/nats.go"

	"atsap-api/cmd/atsap-api/internal/wiring"
	"atsap-api/internal/config"
	atsapbxv1connect "atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	identityapp "atsap-api/internal/identity/application"
	identityrpc "atsap-api/internal/identity/rpc"
	licensingdomain "atsap-api/internal/licensing/domain"
	licensingrpc "atsap-api/internal/licensing/rpc"
	"atsap-api/internal/logging"
	atsapnats "atsap-api/internal/nats"
	pbxasterisk "atsap-api/internal/pbx/acl/asterisk"
	"atsap-api/internal/pbx/acl/sipprobe"
	pbxapp "atsap-api/internal/pbx/application"
	pbxingress "atsap-api/internal/pbx/ingress"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	pbxrpc "atsap-api/internal/pbx/rpc"
	corepostgres "atsap-api/internal/postgres"
	reportingapp "atsap-api/internal/reporting/application"
	reportingpostgres "atsap-api/internal/reporting/postgres"
	reportingrpc "atsap-api/internal/reporting/rpc"
	"atsap-api/internal/secrets/openbao"
	"atsap-api/internal/server"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/acl"
	"atsap-api/internal/telephony/acl/ami"
	"atsap-api/internal/telephony/acl/ari"
	"atsap-api/internal/telephony/application"
	telephonypostgres "atsap-api/internal/telephony/postgres"
	"atsap-api/internal/telephony/rpc"
)

// outboxPollInterval is how often the outbox worker polls for
// unpublished rows. A dev-appropriate default; not yet configurable —
// no need has arisen for this walking skeleton.
const outboxPollInterval = 2 * time.Second

// agentSweepInterval is how often the agent sweeper runs (LLD-03 §3.1.1
// item 8: 5 s, installation scope; not yet configurable).
const agentSweepInterval = 5 * time.Second

// The startup sweep's bounds (LLD-01 §22): it lists the engine up to
// startupSweepAttempts times, startupSweepBackoff apart, and gives up
// after startupSweepTimeout in all, so startup is never held for long.
const (
	startupSweepAttempts = 5
	startupSweepBackoff  = 2 * time.Second
	startupSweepTimeout  = 30 * time.Second
)

func main() {
	// Serving under OpenBao: wait for the Agent's files before reading
	// config, so a start while OpenBao is sealed recovers by itself after
	// the unseal (D14.8).
	if !awaitSecrets() {
		os.Exit(0) // stopped while waiting for the Agent's files
	}
	os.Exit(run())
}

// run is the service and its subcommands. It returns the process exit
// code instead of calling os.Exit, so every deferred cleanup (signal
// handling, the database pools, the event bus) runs before the process
// ends.
func run() int {
	cfg, err := config.Load()
	if err != nil {
		// Logger isn't built yet (it needs cfg.LogLevel); a bare
		// stderr message is the correct fallback for a config error
		// that happens before anything else can start.
		_, _ = os.Stderr.WriteString("failed to load config: " + err.Error() + "\n")
		return 1
	}

	if code, ran := runSubcommand(cfg); ran {
		return code
	}

	logger := logging.New(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// --- Postgres: app pool (RLS-scoped, atsapbx_app) ---
	appPool, err := corepostgres.Open(ctx, cfg.DatabaseURL,
		corepostgres.WithPasswordFile(cfg.DatabasePasswordFile), corepostgres.WithLogger(logger))
	if err != nil {
		logger.Error("failed to open app database pool", "error", err)
		return 1
	}
	defer appPool.Close()

	if err := corepostgres.MigrateUp(cfg.DatabaseURL, "migrations",
		corepostgres.WithPasswordFile(cfg.DatabasePasswordFile), corepostgres.WithLogger(logger)); err != nil {
		logger.Error("failed to run migrations", "error", err)
		return 1
	}

	// --- Postgres: outbox worker pool (BYPASSRLS, atsap_outbox_worker).
	// A raw *pgxpool.Pool, not the tenant-scoped Pool wrapper: this role
	// deliberately bypasses RLS to read across every tenant's outbox
	// rows (docs/hld/03-domain-model.md §5) — WithTenant's per-transaction
	// SET LOCAL app.tenant_id would be meaningless for it.
	workerPGPool, err := corepostgres.NewPool(ctx, cfg.DatabaseWorkerURL,
		corepostgres.WithPasswordFile(cfg.DatabaseWorkerPasswordFile), corepostgres.WithLogger(logger))
	if err != nil {
		logger.Error("failed to open outbox worker database pool", "error", err)
		return 1
	}
	defer workerPGPool.Close()

	// --- NATS + outbox worker ---
	nc, err := natsgo.Connect(cfg.NATSURL)
	if err != nil {
		logger.Error("failed to connect to NATS", "error", err)
		return 1
	}
	defer nc.Close()

	natsPublisher, err := atsapnats.NewPublisher(ctx, nc)
	if err != nil {
		logger.Error("failed to create NATS publisher", "error", err)
		return 1
	}

	outboxWorker := corepostgres.NewOutboxWorker(workerPGPool, natsPublisher, logger)
	go outboxWorker.Run(ctx, outboxPollInterval)

	// --- Asterisk ACL ---
	ariClient := ari.New(cfg.ARIURL, cfg.ARIUsername, cfg.ARIPassword, cfg.ARIAppName)
	amiClient := ami.New(cfg.AMIAddr, cfg.AMIUsername, cfg.AMIPassword, func(msg ami.Message) {
		logger.Info("ami event", "event", msg["Event"], "channel", msg["Channel"])
	}, logger)

	registry := acl.NewCorrelationRegistry()
	mediaGateway := acl.NewMediaGatewayAdapter(ariClient)
	callStore := telephonypostgres.NewCallStore(appPool)

	licenseManager, err := newLicenseManager(ctx, appPool, licensingdomain.TrustedKeys(), cfg.LicenseToken, cfg.LicensingConfirmer, logger)
	if err != nil {
		logger.Error("licensing", "error", err)
		return 1
	}
	// After intake, so the start-up confirmation sees the applied
	// licence; it stops with the app's shutdown context (D4).
	startLicenceConfirmation(ctx, licenseManager, time.Hour, logger)

	callService := application.NewService(
		mediaGateway,
		callStore,
		licenseManager,
		application.NewAlwaysPermitCompliance(), // LLD-04 replaces this
		registry,
		20, // TimeoutSeconds, PRD §11.1 Presenting default
		logger,
	)

	eventLoop := acl.NewEventLoop(registry, callService, logger)
	eventLoop.SetChannelVariableReader(ariClient)

	go connectAMI(ctx, amiClient, logger)

	// The startup sweep (LLD-01 §22 "App restarted, engine alive", no
	// FL-04 re-adoption): before the app takes any ARI event, and before
	// the queue dispatcher's recovery, hang up every channel the app owns
	// and destroy every bridge it named. Bounded, so an unreachable engine
	// never holds startup.
	sweepCtx, cancelSweep := context.WithTimeout(ctx, startupSweepTimeout)
	application.SweepEngineAtStartup(sweepCtx, acl.NewEngineSweepAdapter(ariClient), application.StartupSweepConfig{
		AppName: cfg.ARIAppName, Attempts: startupSweepAttempts, Backoff: startupSweepBackoff,
	}, logger)
	cancelSweep()

	go func() {
		err := ariClient.StreamEvents(ctx, func(ev ari.Event) {
			eventLoop.Handle(ctx, ev)
		}, logger)
		if err != nil && ctx.Err() == nil {
			logger.Error("ari: event stream stopped", "error", err)
		}
	}()

	// --- Public API ---
	//
	// Every service is mounted WITH the auth interceptor. AuthenticateUser
	// is the single exempt procedure, by its exact name, because a caller
	// cannot hold a token before obtaining one.
	//
	// TelephonyService was previously mounted without it, taking whatever
	// tenant the caller put in the request body — so anyone who could
	// reach the port could read any tenant's call by naming it. That was a
	// documented concession from LLD-02, made when no wire-level
	// AuthenticateUser existed to mint the e2e suite a token; it is closed
	// here (auth-cutover-connectrpc).
	identitySvc, identityStore, err := newIdentity(ctx, cfg, appPool, licenseManager, logger)
	if err != nil {
		logger.Error("failed to start identity", "error", err)
		return 1
	}
	statusRelay := &tenantStatusRelay{}
	identitySvc = identitySvc.WithTenantStatusObserver(statusRelay)
	// The Trials view's extension counts come from pbx, wired below.
	identitySvc = identitySvc.WithExtensionCounter(statusRelay.extensionCounter())
	trusted, err := identityrpc.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		logger.Error("invalid ATSAPBX_TRUSTED_PROXIES", "error", err)
		return 1
	}
	sources := identityrpc.NewSourceResolver(trusted)
	if cfg.CookieInsecure {
		logger.Warn("ATSAPBX_COOKIE_INSECURE is set: the session cookie is sent without Secure. Dev rig only.")
	}
	identityHandler := identityrpc.NewIdentityHandler(identitySvc).WithSourceResolver(sources)
	// newInterceptor is every service's auth interceptor: AuthenticateUser
	// exempt by exact name, and a must-change token confined to changing
	// its password (D-64) in every service alike.
	newInterceptor := func(matcher identityapp.TenantMatcher) *identityapp.AuthInterceptor {
		return identityapp.NewAuthInterceptor(identitySvc, matcher).
			ExemptProcedure(identityapp.AuthenticateUserProcedure).
			AllowWhilePasswordChange(identityrpc.PasswordChangeProcedures...)
	}
	authInterceptor := newInterceptor(identityrpc.TenantID)
	identityPath, identityRPC := atsapbxv1connect.NewIdentityServiceHandler(identityHandler,
		connectrpc.WithInterceptors(authInterceptor))

	// AuthService: console sign-in and sessions (D-62). Its public
	// procedures are exempt by exact name; SignOut and ChangePassword
	// require a bearer token like everything else.
	authServiceInterceptor := newInterceptor(noTenantInRequest).ExemptProcedures(identityrpc.AuthPublicProcedures...)
	authPath, authRPC := atsapbxv1connect.NewAuthServiceHandler(
		identityrpc.NewAuthHandler(identitySvc, sources, cfg.CookieInsecure),
		connectrpc.WithInterceptors(authServiceInterceptor))

	// TelephonyService carries its own tenant matcher, so the interceptor
	// refuses a body tenant that is not the token's rather than trusting
	// the caller's word for which tenant they are reading.
	telephonyHandler := rpc.NewTelephonyHandler(application.NewCallQueries(callStore, callStore))
	telephonyInterceptor := newInterceptor(rpc.TenantID)
	rpcPath, rpcHandler := atsapbxv1connect.NewTelephonyServiceHandler(telephonyHandler,
		connectrpc.WithInterceptors(telephonyInterceptor))

	reportingHandler := reportingrpc.NewHandler(reportingapp.NewService(appPool, reportingpostgres.NewStore(appPool), identityStore))
	reportingPath, reportingRPC := atsapbxv1connect.NewReportingServiceHandler(reportingHandler,
		connectrpc.WithInterceptors(newInterceptor(reportingrpc.TenantID)))

	handlers := map[string]http.Handler{
		rpcPath:       rpcHandler,
		identityPath:  identityRPC,
		authPath:      authRPC,
		reportingPath: reportingRPC,
	}

	// PbxService: extension configuration. Mounted WITH the same auth
	// interceptor — every method mutates or reads tenant configuration,
	// and none of it is reachable without a token.
	//
	// The realm passed here MUST match the engine's: the credential
	// digest is computed over it (LLD-03 §7.3).
	projector := pbxasterisk.NewProjector(projectorConfig(cfg), appPool)
	pbxSvc := pbxapp.NewService(
		appPool,
		pbxpostgres.NewStore(),
		pbxpostgres.NewTrunkStore(),
		pbxpostgres.NewRouteStore(),
		licenseManager,
		projector,
		identitySvc,
		identityStore,
		cfg.SIPRealm,
	).WithTrialLimits(wiring.PBXTrialLimits{Reader: identityStore}).WithPlacement(pbxapp.Placement{
		// PlaceCall originates through telephony-core's own CallService —
		// the same one the event loop drives — so a placed call is an
		// ordinary call from that point on (LLD-03 §4.1).
		Calls:     callService,
		Status:    callStatusAdapter{calls: callStore},
		Addresser: pbxasterisk.Addresser{},
		Legs:      pbxpostgres.NewCallLegStore(),
		// Click-to-call rings the caller first; the timeout is
		// ATSAPBX_PLACEMENT_CALLER_TIMEOUT (default 30 s).
		CallerTimeout: cfg.PlacementCallerTimeout,
	})
	statusRelay.pbx = pbxSvc
	// The trial sweeper runs on every instance; the trial row's lock makes
	// the second a no-op (self-signup-google design D4).
	logger.Info("trial sweeper started", "interval", identityapp.TrialSweepInterval.String())
	go identitySvc.RunTrialSweeper(ctx, identityapp.TrialSweepInterval)
	// Inbound numbers and the emergency profile live beside the
	// configuration stores; the router answers telephony-core's
	// InboundRouter port through the composition root, never an import
	// (LLD-03 §4.2). pbx-core is constructed before telephony needs it.
	// Where devices register: the installation's public face, which only
	// the installer knows (pbx-sip-registrar-settings).
	pbxSvc = pbxSvc.WithAssignments(pbxpostgres.NewAssignmentStore(), identityStore)
	// Every extension has a mailbox, created and renamed with it
	// (pbx-voicemail design D2).
	pbxSvc = pbxSvc.WithMailboxes(pbxpostgres.NewMailboxStore())
	// MWI start-up publish and 60 s reconciler over voicemail_mwi_changed
	// (pbx-voicemail task 4.3, design D8). Returned instance is handed to
	// deposit, message RPC, retrieval, and retention callers as they wire.
	_ = startVoicemailMWI(ctx, appPool, ariClient, logger)
	var (
		closeStager    func()
		voicemailAudio pbxports.VoicemailAudioDeleter
	)
	pbxSvc, voicemailAudio, closeStager, err = wireVoicemailRuntime(ctx, cfg, appPool, identityStore, ariClient, callService, pbxSvc, logger)
	if err != nil {
		logger.Error("failed to start voicemail runtime", "error", err)
		return 1
	}
	defer closeStager()
	pbxSvc = pbxSvc.WithFlows(pbxpostgres.NewFlowStore())
	// Queues and their members (pbx-queues design D3); this also enables
	// the `queue` flow destination kind.
	pbxSvc = pbxSvc.WithQueues(pbxpostgres.NewQueueStore(), pbxpostgres.NewAgentStore())
	// A goto queue joins the caller (design D5): the entry, its ENTERQUEUE
	// event, the outbox fact and acd_wake commit together.
	pbxSvc = pbxSvc.WithQueueEntries(pbxapp.QueueEntryDeps{
		Entries: pbxpostgres.NewQueueEntryStore(),
		Events:  pbxpostgres.NewQueueEventStore(),
		Outbox:  pbxpostgres.NewOutboxStore(),
		Waker:   pbxpostgres.NewAgentStore(),
		// The join-empty rule reads the queue's members (task 4.3).
		Members: pbxpostgres.NewDispatchStore(),
	})
	// Stored IVR schedules (pbx-ivr-flow-graph D4); the tenant zone is
	// identity's, read through pbx's TenantZones port (D-20).
	pbxSvc = pbxSvc.WithSchedules(pbxpostgres.NewScheduleStore(), identityStore)
	pbxSvc = pbxSvc.WithRegistrar(pbxports.SipRegistrar{
		Host: cfg.SIPPublicHost, Port: cfg.SIPPublicPort, Transport: cfg.SIPPublicTransport,
		WebRTCURL:  cfg.SIPWebRTCURL,
		ICEServers: iceServers(cfg),
	})
	pbxSvc = pbxSvc.
		WithEmergencyStores(pbxpostgres.NewInboundNumberStore(), pbxpostgres.NewEmergencyStore()).
		WithInbound(pbxapp.Inbound{
			Addresser: pbxasterisk.Addresser{},
			Numbers:   pbxpostgres.NewInboundNumberStore(),
			Emergency: pbxpostgres.NewEmergencyStore(),
			Legs:      pbxpostgres.NewCallLegStore(),
			Status:    callStatusAdapter{calls: callStore},
			// identity's tenant status, read through pbx's own port
			// (self-signup-google D7, D-20).
			Tenants: identityStore,
			// Late binding on purpose: the closure reads the
			// variable, so health reports land on the fully wired
			// service, not the pre-inbound clone.
			ReportHealth: func(ctx context.Context, id shareddomain.TrunkID, code int, latency time.Duration) error {
				return pbxSvc.ReportRouteHealth(ctx, id, code, latency)
			},
		})
	// Trunk health is the platform's own observation (D-74): every trunk
	// is checked on a schedule, and at once when created or re-addressed.
	// Carrier calls enter through one ingress the platform attributes
	// (D-77): make sure it exists and that no per-trunk identify row from
	// before competes with it.
	if err := projector.EnsureIngress(ctx); err != nil {
		logger.Error("failed to project the carrier ingress", "error", err)
		return 1
	}
	carrierAlerter, err := newCarrierAlerter(cfg, identityStore, logger)
	if err != nil {
		logger.Error("carrier alerts", "error", err)
		return 1
	}
	pbxSvc = wireFraudGuard(pbxSvc.WithCarrierAlerter(carrierAlerter), carrierAlerter)
	trunkProber := pbxapp.NewTrunkProber(appPool, pbxpostgres.NewTrunkStore(), projector, &sipprobe.Prober{}, cfg.TrunkProbeInterval, logger).
		WithCarrierAlerter(carrierAlerter)
	pbxSvc = pbxSvc.WithTrunkChecker(trunkProber)
	go trunkProber.Run(ctx)
	// A signed-up trial's live-call cap (self-signup-google design D6). Set
	// before the router, so no routed call is ever screened uncapped.
	callService.SetTenantCallLimit(wiring.TelephonyCallLimit{Pool: appPool, Reader: identityStore})
	callService.SetCallAdmissions(callStore)
	callService.SetInboundRouter(pbxSvc)
	// Calls on the shared carrier ingress name no tenant: pbx-core
	// attributes each by its source address and the number dialled (D-77).
	callService.SetInboundAttributor(pbxingress.NewAttributor(pbxpostgres.NewIngressStore(appPool), logger))
	// Agents (pbx-queues design D1): the state RPCs and the sweeper that
	// runs their timers every 5 s on any instance. Queue memberships decide
	// login ("not in any queue"), the acd_wake payload and the sweeper's
	// logout of an agent left in no queue.
	// The queue event log's monthly partitions, two months ahead (design
	// D7): at start-up and then daily. Idempotent and serialized across
	// instances; a failure is logged and the app goes on, since events
	// then land in the DEFAULT partition.
	go pbxapp.KeepQueueEventPartitions(ctx, appPool, pbxpostgres.NewQueueEventStore(), pbxapp.QueueEventPartitionsEvery, nil, logger)
	agentSvc := pbxapp.NewAgentService(appPool, pbxapp.AgentDeps{
		Agents:        pbxpostgres.NewAgentStore(),
		Extensions:    pbxpostgres.NewStore(),
		Assignments:   pbxpostgres.NewAssignmentStore(),
		Registrations: projector,
		Principals:    identityStore,
		Authz:         identitySvc,
		Audit:         identityStore,
		Memberships:   pbxpostgres.NewQueueStore(),
		Events:        pbxpostgres.NewQueueEventStore(),
	})
	// Queue outcomes (design D4/D5): telephony reports answers, misses and
	// ends through its QueueOutcome port, which pbx-core implements, and
	// pbx-core cancels offers through telephony's QueueMedia. Both are
	// telephony's ports; neither context imports the other.
	queueOutcomes := pbxapp.NewQueueOutcomes(appPool, pbxapp.QueueOutcomeDeps{
		Agents:  agentSvc,
		Entries: pbxpostgres.NewQueueEntryStore(),
		Events:  pbxpostgres.NewQueueEventStore(),
		Queues:  pbxpostgres.NewQueueStore(),
		Outbox:  pbxpostgres.NewOutboxStore(),
		Locator: pbxpostgres.NewQueueEntryLocator(appPool),
		Waker:   pbxpostgres.NewAgentStore(),
		Logger:  logger,
	})
	queueOutcomes.SetMedia(callService)
	callService.SetQueueOutcome(queueOutcomes)
	// The queue dispatcher (design D5): this instance tries every enabled
	// queue's lock every 5 s, plans on acd_wake and a 1 s tick, and rings
	// agents through telephony's QueueMedia after each offer commits. The
	// in-use test reads telephony's live calls. On shutdown it stops and
	// releases its locks before the process exits.
	dispatchSessions := pbxpostgres.NewDispatchSessions(appPool)
	stopDispatcher := startQueueDispatcher(ctx, pbxapp.DispatcherDeps{
		Locks:         dispatchSessions,
		Candidates:    dispatchSessions,
		Wakes:         dispatchSessions,
		Queues:        pbxpostgres.NewQueueStore(),
		Entries:       pbxpostgres.NewQueueEntryStore(),
		Events:        pbxpostgres.NewQueueEventStore(),
		Outbox:        pbxpostgres.NewOutboxStore(),
		Agents:        pbxpostgres.NewAgentStore(),
		Dispatch:      pbxpostgres.NewDispatchStore(),
		Registrations: projector,
		Addresser:     pbxasterisk.Addresser{},
		LiveCalls:     callService,
		Media:         callService,
		Outcomes:      queueOutcomes,
		// An exiting caller's destination resolves through the flow
		// resolver (max wait, leave-empty; task 4.3).
		Overflow: pbxSvc,
		Logger:   logger,
	})
	logger.Info("agent sweeper started", "interval", agentSweepInterval.String())
	go pbxapp.NewAgentSweeper(agentSvc, pbxpostgres.NewAgentSweepStore(appPool), logger).WithQueueOutcomes(queueOutcomes).Run(ctx, agentSweepInterval)
	mailboxSvc := pbxapp.NewMailboxService(appPool, pbxapp.MailboxDeps{
		Mailboxes:  pbxpostgres.NewMailboxStore(),
		Settings:   pbxpostgres.NewVoicemailSettingsStore(),
		Pins:       pbxpostgres.NewPhonePinStore(),
		Extensions: pbxpostgres.NewStore(),
		Principals: identityStore,
		Authz:      identitySvc,
		Audit:      identityStore,
	})
	if err := startVoicemailWorkers(ctx, cfg, appPool, identityStore, voicemailAudio, newMailboxLamp(ariClient), logger); err != nil {
		logger.Error("voicemail workers", "error", err)
		return 1
	}
	pbxHandler := pbxrpc.NewPbxHandler(pbxSvc).WithAgents(agentSvc).WithQueues(pbxSvc).WithMailboxes(mailboxSvc)
	pbxHandler, err = wireVoicemailMessages(cfg, appPool, identitySvc, identityStore, pbxHandler, handlers, newMailboxLamp(ariClient), logger)
	if err != nil {
		logger.Error("voicemail media wiring", "error", err)
		return 1
	}
	pbxPath, pbxRPC := atsapbxv1connect.NewPbxServiceHandler(pbxHandler,
		connectrpc.WithInterceptors(authInterceptor))
	handlers[pbxPath] = pbxRPC

	// LicensingService: the installation's licence (LLD-08 §6). Mounted
	// behind the same auth interceptor; its requests name no tenant.
	licensingInterceptor := newInterceptor(noTenantInRequest)
	licensingPath, licensingRPC := atsapbxv1connect.NewLicensingServiceHandler(
		licensingrpc.NewHandler(licenseManager.inner,
			licenceAuthority{identity: identitySvc}, licenceAuditor{identity: identitySvc}),
		connectrpc.WithInterceptors(licensingInterceptor))
	handlers[licensingPath] = licensingRPC

	checkers := readinessCheckers(cfg, appPool, nc, ariClient)

	httpSrv := server.NewWithHandlers(cfg.HTTPAddr, checkers, handlers)
	go func() {
		logger.Info("http server listening", "addr", cfg.HTTPAddr)
		if err := httpSrv.ListenAndServe(); err != nil {
			logger.Info("http server stopped", "error", err)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down")
	_ = server.Shutdown(context.Background(), httpSrv, 10*time.Second)
	stopDispatcher(10 * time.Second)
	_ = amiClient.Close()
	return 0
}

// startQueueDispatcher runs the queue dispatcher until ctx ends. The
// returned wait blocks until it has stopped and released its locks, or
// until timeout (the locks then go with the process's connections).
func startQueueDispatcher(ctx context.Context, deps pbxapp.DispatcherDeps) (wait func(timeout time.Duration)) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		pbxapp.NewDispatcher(deps).Run(ctx)
	}()
	return func(timeout time.Duration) {
		select {
		case <-done:
		case <-time.After(timeout):
			deps.Logger.Warn("queue dispatcher did not stop in time; its locks go with the connections")
		}
	}
}

// runSubcommand runs an operator subcommand named by the first argument,
// reporting whether there was one.
func runSubcommand(cfg config.Config) (code int, ran bool) {
	if len(os.Args) < 2 {
		return 0, false
	}
	switch os.Args[1] {
	case "bootstrap":
		// `atsap-api bootstrap` creates the first tenant and administrator
		// of an empty installation. It is the one operator-only path that
		// exists outside the API's token cycle (identity-api task 3.3).
		return runBootstrap(cfg), true
	case "pbx":
		// `atsap-api pbx reconcile` compares the media engine's
		// configuration against the platform's records. Operator-invoked,
		// never scheduled (LLD-03 design D6).
		return runPbx(cfg), true
	case "admin":
		// `atsap-api admin reset-password` is off-network recovery for an
		// installation nobody can sign in to (D-66).
		return runAdmin(cfg), true
	case "storage":
		// `atsap-api storage rewrap` rotates wrapped tenant data keys onto
		// the current platform KEK (pbx-voicemail design D13).
		return runStorage(cfg), true
	}
	return 0, false
}

// iceServers is the browser's STUN/TURN configuration. Empty TURN URLs
// falls back to host candidates (and the browser's own STUN default is
// not used: SIP.js is configured explicitly).
func iceServers(cfg config.Config) []pbxports.ICEServer {
	if len(cfg.TURNURLs) == 0 {
		return nil
	}
	return []pbxports.ICEServer{{URLs: cfg.TURNURLs, Username: cfg.TURNUsername, Credential: cfg.TURNCredential}}
}

// wireFraudGuard attaches the tenant fraud guard when an alerter is
// available. Kept out of run to keep its cognitive complexity bounded.
func wireFraudGuard(svc *pbxapp.Service, alerter pbxports.CarrierAlerter) *pbxapp.Service {
	var fraudAlerter pbxports.FraudAlerter
	if alerter != nil {
		fraudAlerter, _ = alerter.(pbxports.FraudAlerter)
	}
	return svc.WithFraudGuard(
		pbxpostgres.NewOutboundPolicyStore(), pbxpostgres.NewSpendStore(), pbxpostgres.NewAttemptStore(), fraudAlerter)
}

// readinessCheckers builds the HTTP readiness checks. Kept out of run to
// keep its cognitive complexity bounded.
func readinessCheckers(cfg config.Config, appPool *corepostgres.Pool, nc *natsgo.Conn, ariClient *ari.Client) []server.Checker {
	checkers := []server.Checker{
		{Name: "postgres", Check: func(ctx context.Context) error { return appPool.Unwrap().Ping(ctx) }},
		{Name: "nats", Check: func(context.Context) error {
			if nc.Status() != natsgo.CONNECTED {
				return context.DeadlineExceeded
			}
			return nil
		}},
		wiring.CallEventsChecker(ariClient),
	}
	if cfg.OpenBaoAgentSocket != "" {
		// Degrading, never red (D14.8): with OpenBao sealed or down the app
		// keeps serving with the secrets and connections it holds.
		bao := openbao.NewHealth(cfg.OpenBaoAgentSocket)
		checkers = append(checkers, server.Checker{Name: "openbao", Check: bao.Check, Degrades: true})
	}
	return checkers
}

func connectAMI(ctx context.Context, client interface{ Connect(context.Context) error }, logger *slog.Logger) {
	for {
		if err := client.Connect(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			logger.Warn("ami: connection lost, retrying", "error", err)
			time.Sleep(5 * time.Second)
			continue
		}
	}
}

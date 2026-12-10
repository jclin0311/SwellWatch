// surfalert is the public API. It stores user preferences and reports, sends each
// user's daily report at their chosen time, re-checks a spot's users when
// surfservice reports that the spot's forecast changed, delivers the reports that
// surfservice sends back, and proxies the hour-by-hour forecast from surfservice.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
	_ "time/tzdata" // timezone data for slim containers

	"swellwatch/shared"
	"swellwatch/surfalert/auth"
	"swellwatch/surfalert/notify"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	defaultReportLimit = 10
	maxReportLimit     = 50
)

type app struct {
	users          *mongo.Collection
	reports        *mongo.Collection
	publisher      *shared.Publisher
	notifier       *notify.Dispatcher
	surfserviceURL string
	http           *http.Client
	signIn         *auth.SignIn
}

// userDoc is a user as stored in MongoDB: preferences plus alert state.
// LastWeekend and LastVerdict are what the user was last told: the weekend's
// Saturday (YYYY-MM-DD) and its verdict.
type userDoc struct {
	shared.UserPreferences `bson:",inline"`
	LastWeekend            string `json:"last_weekend,omitempty" bson:"last_weekend,omitempty"`
	LastVerdict            string `json:"last_verdict,omitempty" bson:"last_verdict,omitempty"`
	// NextDailyAt is when the user's next daily report is due (see "Daily reports" below).
	NextDailyAt time.Time `json:"next_daily_at,omitzero" bson:"next_daily_at,omitempty"`
}

// storedReport is a delivered report, kept so clients can show report history.
type storedReport struct {
	ID          string            `json:"id" bson:"report_id"`
	UserID      string            `json:"user_id" bson:"user_id"`
	Kind        string            `json:"kind" bson:"kind"`
	GeneratedAt time.Time         `json:"generated_at" bson:"generated_at"`
	Report      shared.SurfReport `json:"report" bson:"report"`
}

func main() {
	rabbitURL := env("RABBITMQ_URL", "amqp://guest:guest@rabbitmq:5672/")
	mongoURI := env("MONGO_URI", "mongodb://mongo:27017")
	surfserviceURL := env("SURFSERVICE_URL", "http://surfservice:8082")
	port := env("PORT", "8081")
	publicURL := env("PUBLIC_URL", "http://localhost:8080")
	enableJobAPI := env("ENABLE_JOB_API", "false") == "true"
	retention, err := time.ParseDuration(env("REPORT_RETENTION", "720h"))
	if err != nil {
		log.Fatalf("invalid REPORT_RETENTION: %v", err)
	}

	// MongoDB
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	mongoClient, err := mongo.Connect(ctx, options.Client().ApplyURI(mongoURI))
	if err != nil {
		log.Fatalf("connect MongoDB: %v", err)
	}
	if err := mongoClient.Ping(ctx, nil); err != nil {
		log.Fatalf("ping MongoDB: %v", err)
	}
	db := mongoClient.Database("swellwatch")
	users := db.Collection("users")
	reports := db.Collection("reports")
	deliveries := db.Collection("deliveries")
	accounts := db.Collection("accounts")
	sessions := db.Collection("sessions")
	oauthClients := db.Collection("oauth_clients")
	oauthGrants := db.Collection("oauth_grants")
	if err := createIndexes(ctx, users, reports, deliveries, retention); err != nil {
		log.Fatal(err)
	}
	if err := auth.CreateIndexes(ctx, accounts, sessions, oauthGrants); err != nil {
		log.Fatal(err)
	}
	log.Println("connected to MongoDB")

	// RabbitMQ
	conn, err := shared.DialRabbitMQ(rabbitURL)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	consumeCh, err := conn.Channel()
	if err != nil {
		log.Fatalf("open channel: %v", err)
	}
	if err := shared.DeclareQueues(consumeCh); err != nil {
		log.Fatal(err)
	}
	if err := consumeCh.Qos(10, 0, false); err != nil {
		log.Fatalf("set QoS: %v", err)
	}
	publisher, err := shared.NewPublisher(conn)
	if err != nil {
		log.Fatalf("open publish channel: %v", err)
	}
	shared.WatchConnection(conn, publisher)
	log.Println("connected to RabbitMQ")

	// Notification channels. Each one is enabled by its own configuration; add
	// email here by implementing notify.Sender.
	var senders []notify.Sender
	if token := os.Getenv("TELEGRAM_BOT_TOKEN"); token != "" {
		senders = append(senders, notify.NewTelegram(token))
	}
	twSID, twToken, twFrom := os.Getenv("TWILIO_ACCOUNT_SID"), os.Getenv("TWILIO_AUTH_TOKEN"), os.Getenv("TWILIO_FROM")
	switch {
	case twSID != "" && twToken != "" && twFrom != "":
		senders = append(senders, notify.NewTwilio(twSID, twToken, twFrom))
	case twSID != "" || twToken != "" || twFrom != "":
		log.Printf("SMS disabled: set all of TWILIO_ACCOUNT_SID, TWILIO_AUTH_TOKEN and TWILIO_FROM")
	}
	notifier := notify.NewDispatcher(mongoLedger{deliveries}, senders...)
	log.Printf("notification channels enabled: %v (messages for other channels are logged)", notifier.Channels())

	a := &app{
		users:          users,
		reports:        reports,
		publisher:      publisher,
		notifier:       notifier,
		surfserviceURL: surfserviceURL,
		http:           &http.Client{Timeout: 35 * time.Second},
		signIn: auth.NewSignIn(os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET"),
			publicURL, os.Getenv("ALLOWED_EMAILS"), accounts, sessions),
	}

	// Consume finished reports.
	reportMsgs, err := consumeCh.Consume(shared.ReportQueue, "", false, false, false, false, nil)
	if err != nil {
		log.Fatalf("consume %s: %v", shared.ReportQueue, err)
	}
	go func() {
		for d := range reportMsgs {
			a.handleReport(d)
		}
		// No reconnect logic: exit and let Docker restart us rather than run on
		// without delivering any reports.
		log.Fatalf("RabbitMQ %s channel closed; exiting so the service restarts", shared.ReportQueue)
	}()

	// Spots whose forecast changed: re-check their users.
	spotMsgs, err := consumeCh.Consume(shared.SpotUpdateQueue, "", false, false, false, false, nil)
	if err != nil {
		log.Fatalf("consume %s: %v", shared.SpotUpdateQueue, err)
	}
	go func() {
		for d := range spotMsgs {
			a.handleSpotUpdate(d)
		}
		log.Fatalf("RabbitMQ %s channel closed; exiting so the service restarts", shared.SpotUpdateQueue)
	}()

	// Daily reports at each user's own time.
	loopCtx, stopLoop := context.WithCancel(context.Background())
	defer stopLoop()
	go a.runDailyLoop(loopCtx)

	// HTTP API.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /spots", a.handleSpots)
	mux.HandleFunc("GET /channels", a.handleChannels)
	mux.HandleFunc("GET /spots/{spot_id}/forecast", a.handleForecast)
	// Sign-in with Google (auth.go).
	a.signIn.Routes(mux)
	// The signed-in user's own data. There is no way to name another user.
	mux.HandleFunc("GET /me", a.signIn.SignedIn(a.handleMe))
	mux.HandleFunc("GET /me/preferences", a.signIn.SignedIn(a.handleGetPreferences))
	mux.HandleFunc("POST /me/preferences", a.signIn.SignedIn(a.handlePreferences))
	mux.HandleFunc("DELETE /me/preferences", a.signIn.SignedIn(a.handleDeletePreferences))
	mux.HandleFunc("GET /me/reports", a.signIn.SignedIn(a.handleListReports))
	if enableJobAPI {
		mux.HandleFunc("POST /jobs/{kind}", a.handleTriggerJob)
		log.Println("job API enabled: POST /jobs/{kind}")
	}
	if a.signIn.Enabled() {
		// Claude and other MCP clients sign in through OAuth (auth/oauth.go), and
		// each tool acts on the account that signed in.
		o := auth.NewOAuthServer(publicURL, oauthClients, oauthGrants, a.signIn)
		o.Routes(mux, a.mcpHandler())
		log.Printf("MCP server enabled at %s, with OAuth sign-in", o.Resource())
	} else {
		log.Println("MCP server is off: it needs Google sign-in (GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET)")
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	server := &http.Server{Addr: ":" + port, Handler: withAPIPrefix(mux), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen on %s: %v", server.Addr, err)
		}
	}()
	log.Printf("surfalert listening on :%s", port)

	// Graceful shutdown.
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("shutting down surfalert")
	stopLoop()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	_ = server.Shutdown(shutdownCtx)
	_ = mongoClient.Disconnect(shutdownCtx)
}

func createIndexes(ctx context.Context, users, reports, deliveries *mongo.Collection, retention time.Duration) error {
	if _, err := users.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "user_id", Value: 1}},
		Options: options.Index().SetUnique(true),
	}); err != nil {
		return fmt.Errorf("create users index: %w", err)
	}
	// The daily loop looks up due users every minute.
	if _, err := users.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "next_daily_at", Value: 1}},
	}); err != nil {
		return fmt.Errorf("create next_daily_at index: %w", err)
	}
	if _, err := reports.Indexes().CreateMany(ctx, []mongo.IndexModel{
		// Redelivered report messages upsert onto the same document.
		{Keys: bson.D{{Key: "report_id", Value: 1}}, Options: options.Index().SetUnique(true)},
		// Newest reports first for one user.
		{Keys: bson.D{{Key: "user_id", Value: 1}, {Key: "generated_at", Value: -1}}},
	}); err != nil {
		return fmt.Errorf("create reports indexes: %w", err)
	}
	if _, err := deliveries.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "message_id", Value: 1}, {Key: "channel", Value: 1}},
		Options: options.Index().SetUnique(true),
	}); err != nil {
		return fmt.Errorf("create deliveries index: %w", err)
	}
	// MongoDB deletes reports and delivery records older than the retention
	// period. Changing REPORT_RETENTION later conflicts with the existing
	// indexes: drop the "*_ttl" indexes first, or the old period stays in force.
	ttl := int32(retention.Seconds())
	for _, idx := range []struct {
		c     *mongo.Collection
		field string
	}{{reports, "generated_at"}, {deliveries, "sent_at"}} {
		if _, err := idx.c.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys:    bson.D{{Key: idx.field, Value: 1}},
			Options: options.Index().SetName(idx.field + "_ttl").SetExpireAfterSeconds(ttl),
		}); err != nil {
			log.Printf("%s TTL index not updated, keeping the existing one: %v", idx.c.Name(), err)
		}
	}
	return nil
}

// withAPIPrefix serves every route both as is (/me) and under /api (/api/me).
// The page calls /api/...: locally Caddy and Vite remove the prefix before
// forwarding, while CloudFront in the cloud forwards the path unchanged.
func withAPIPrefix(h http.Handler) http.Handler {
	root := http.NewServeMux()
	root.Handle("/api/", http.StripPrefix("/api", h))
	root.Handle("/", h)
	return root
}

// GET /spots lists the spots users can pick.
func (a *app) handleSpots(w http.ResponseWriter, _ *http.Request) {
	shared.WriteJSON(w, http.StatusOK, sortedSpots())
}

// GET /channels lists the notification channels this server can deliver on.
func (a *app) handleChannels(w http.ResponseWriter, _ *http.Request) {
	shared.WriteJSON(w, http.StatusOK, a.notifier.Channels())
}

// GET /spots/{spot_id}/forecast?swell_min_ft=&swell_max_ft=&wind_min_kt=&wind_max_kt=&tide_min_ft=&tide_max_ft=
// proxies surfservice's hour-by-hour forecast and weekend plan, so clients only
// ever talk to surfalert.
func (a *app) handleForecast(w http.ResponseWriter, r *http.Request) {
	spotID := r.PathValue("spot_id")
	if _, ok := shared.Spots[spotID]; !ok {
		shared.WriteError(w, http.StatusNotFound, "unknown spot_id")
		return
	}
	q := url.Values{}
	for _, k := range shared.RangeParams {
		if v := r.URL.Query().Get(k); v != "" {
			q.Set(k, v)
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, a.forecastURL(spotID, q), nil)
	if err != nil {
		shared.WriteError(w, http.StatusInternalServerError, "build forecast request")
		return
	}
	resp, err := a.http.Do(req)
	if err != nil {
		log.Printf("forecast proxy for %s: %v", spotID, err)
		shared.WriteError(w, http.StatusBadGateway, "forecast service unavailable")
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// forecastURL is surfservice's forecast for a spot, checked against the ranges in q.
func (a *app) forecastURL(spotID string, q url.Values) string {
	target := a.surfserviceURL + "/forecast/" + url.PathEscape(spotID)
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	return target
}

// GET /me returns the signed-in account: user id, email, name and picture.
func (a *app) handleMe(w http.ResponseWriter, _ *http.Request, acct auth.Account) {
	shared.WriteJSON(w, http.StatusOK, acct)
}

// POST /me/preferences creates or updates the signed-in user's preferences, then
// requests a confirmation and the latest report right away.
func (a *app) handlePreferences(w http.ResponseWriter, r *http.Request, acct auth.Account) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var prefs shared.UserPreferences
	if err := json.NewDecoder(r.Body).Decode(&prefs); err != nil {
		shared.WriteError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	prefs.UserID = acct.UserID // whatever the body says, it is always your own
	saved, next, err := a.savePreferences(r.Context(), prefs)
	var invalid inputError
	switch {
	case errors.As(err, &invalid):
		shared.WriteError(w, http.StatusUnprocessableEntity, err.Error())
		return
	case err != nil:
		log.Printf("save preferences for %s: %v", prefs.UserID, err)
		shared.WriteError(w, http.StatusInternalServerError, "failed to save preferences")
		return
	}
	shared.WriteJSON(w, http.StatusOK, map[string]any{
		"saved":         saved,
		"next_daily_at": next,
		"message":       "preferences saved; a confirmation and the latest report are on their way",
	})
}

// inputError is a problem with what the caller sent, as opposed to a server failure.
type inputError struct{ msg string }

func (e inputError) Error() string { return e.msg }

// savePreferences validates and stores a user's preferences, schedules their next
// daily report and requests a confirmation plus the latest report. The website
// (POST /me/preferences) and the MCP tool update_my_settings both save through here.
func (a *app) savePreferences(ctx context.Context, prefs shared.UserPreferences) (shared.UserPreferences, time.Time, error) {
	prefs.ApplyDefaults()
	if err := prefs.Validate(); err != nil {
		return prefs, time.Time{}, inputError{err.Error()}
	}
	for channel := range prefs.Contacts {
		if !a.notifier.Enabled(channel) {
			return prefs, time.Time{}, inputError{fmt.Sprintf("channel %s is not enabled on this server (enabled: %v)", channel, a.notifier.Channels())}
		}
	}
	next, err := prefs.NextDaily(time.Now())
	if err != nil { // Validate already checked the time and zone
		return prefs, time.Time{}, inputError{err.Error()}
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Upsert by user_id so re-registering updates instead of duplicating.
	// LastWeekend and LastVerdict are empty here, so omitempty leaves them as they are.
	if _, err := a.users.UpdateOne(ctx,
		bson.M{"user_id": prefs.UserID},
		bson.M{"$set": userDoc{UserPreferences: prefs, NextDailyAt: next}},
		options.Update().SetUpsert(true)); err != nil {
		return prefs, time.Time{}, err
	}

	if err := a.publisher.PublishJSON(ctx, shared.RequestQueue, shared.Request{Kind: shared.KindSaved, Prefs: prefs}); err != nil {
		log.Printf("request first report for %s: %v", prefs.UserID, err)
	}
	return prefs, next, nil
}

// loadUser returns a stored user, or mongo.ErrNoDocuments.
func (a *app) loadUser(ctx context.Context, userID string) (userDoc, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var u userDoc
	if err := a.users.FindOne(ctx, bson.M{"user_id": userID}).Decode(&u); err != nil {
		return u, err
	}
	u.ApplyDefaults() // users saved before the ranges existed see the ranges actually used
	return u, nil
}

// recentReports returns a user's newest reports first.
func (a *app) recentReports(ctx context.Context, userID string, limit int) ([]storedReport, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cursor, err := a.reports.Find(ctx, bson.M{"user_id": userID},
		options.Find().SetSort(bson.D{{Key: "generated_at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	out := []storedReport{}
	if err := cursor.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GET /me/preferences returns the user's saved preferences and alert state,
// or 404 before they first save.
func (a *app) handleGetPreferences(w http.ResponseWriter, r *http.Request, acct auth.Account) {
	u, err := a.loadUser(r.Context(), acct.UserID)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		shared.WriteError(w, http.StatusNotFound, "no preferences saved yet")
	case err != nil:
		shared.WriteError(w, http.StatusInternalServerError, "failed to load preferences")
	default:
		shared.WriteJSON(w, http.StatusOK, u)
	}
}

// DELETE /me/preferences unsubscribes the user and deletes their reports. The
// account stays, so they can sign in and set up again.
func (a *app) handleDeletePreferences(w http.ResponseWriter, r *http.Request, acct auth.Account) {
	userID := acct.UserID
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := a.users.DeleteOne(ctx, bson.M{"user_id": userID})
	if err != nil {
		shared.WriteError(w, http.StatusInternalServerError, "failed to delete user")
		return
	}
	if res.DeletedCount == 0 {
		shared.WriteError(w, http.StatusNotFound, "no preferences saved yet")
		return
	}
	if _, err := a.reports.DeleteMany(ctx, bson.M{"user_id": userID}); err != nil {
		// The user is gone; leftover reports expire through the TTL index.
		log.Printf("delete reports for %s: %v", userID, err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /me/reports?limit=N returns the user's newest reports first.
func (a *app) handleListReports(w http.ResponseWriter, r *http.Request, acct auth.Account) {
	limit := defaultReportLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxReportLimit {
			shared.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", maxReportLimit))
			return
		}
		limit = n
	}

	out, err := a.recentReports(r.Context(), acct.UserID, limit)
	if err != nil {
		shared.WriteError(w, http.StatusInternalServerError, "failed to load reports")
		return
	}
	shared.WriteJSON(w, http.StatusOK, map[string]any{"reports": out})
}

// POST /jobs/{kind} runs a scheduled job now, handy for demos and testing.
// Only registered when ENABLE_JOB_API=true.
func (a *app) handleTriggerJob(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if kind != shared.KindDaily && kind != shared.KindCheck {
		shared.WriteError(w, http.StatusBadRequest, "kind must be daily or check")
		return
	}
	go a.runJob(kind)
	shared.WriteJSON(w, http.StatusAccepted, map[string]string{"started": kind})
}

// runJob enqueues one request per user, for POST /jobs/{kind}.
func (a *app) runJob(kind string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	queued, failed, err := a.queueUsers(ctx, kind, bson.M{})
	if err != nil {
		log.Printf("%s job: %v", kind, err)
		return
	}
	log.Printf("%s job: queued %d users, %d failed", kind, queued, failed)
}

// handleSpotUpdate re-checks every user of a spot whose forecast data changed.
// Each check notifies its user only if their weekend verdict changed.
func (a *app) handleSpotUpdate(d amqp.Delivery) {
	var update shared.SpotUpdate
	if err := json.Unmarshal(d.Body, &update); err != nil || update.SpotID == "" {
		log.Printf("malformed spot update, dead-lettering: %v", err)
		_ = d.Nack(false, false)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	queued, failed, err := a.queueUsers(ctx, shared.KindCheck, bson.M{"spot_id": update.SpotID})
	if err != nil {
		shared.Reject(d, fmt.Errorf("re-check users of %s: %w", update.SpotID, err))
		return
	}
	_ = d.Ack(false)
	log.Printf("forecast changed at %s: queued checks for %d users, %d failed", update.SpotID, queued, failed)
}

// queueUsers enqueues a request of the given kind for every user matching filter.
// One bad user never stops the rest.
func (a *app) queueUsers(ctx context.Context, kind string, filter bson.M) (queued, failed int, err error) {
	cursor, err := a.users.Find(ctx, filter)
	if err != nil {
		return 0, 0, fmt.Errorf("list users: %w", err)
	}
	defer cursor.Close(ctx)

	for cursor.Next(ctx) {
		var prefs shared.UserPreferences
		if err := cursor.Decode(&prefs); err != nil {
			log.Printf("%s: decode user: %v", kind, err)
			failed++
			continue
		}
		if err := a.publisher.PublishJSON(ctx, shared.RequestQueue, shared.Request{Kind: kind, Prefs: prefs}); err != nil {
			log.Printf("%s: enqueue %s: %v", kind, prefs.UserID, err)
			failed++
			continue
		}
		queued++
	}
	return queued, failed, cursor.Err()
}

// handleReport stores and delivers a finished report.
// Daily reports and reports after a save always go out. Checks (after the spot's forecast changed) only notify when the weekend verdict differs
// from what the user was last told, so a steady forecast does not spam anyone.
func (a *app) handleReport(d amqp.Delivery) {
	var msg shared.ReportMessage
	if err := json.Unmarshal(d.Body, &msg); err != nil {
		log.Printf("malformed report, dead-lettering: %v", err)
		_ = d.Nack(false, false)
		return
	}
	// Messages queued by an older surfservice have no id. Give one here; a
	// redelivery then gets a different id, so it may store and send twice.
	if msg.ID == "" {
		msg.ID = shared.NewID()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var user userDoc
	err := a.users.FindOne(ctx, bson.M{"user_id": msg.Prefs.UserID}).Decode(&user)
	if errors.Is(err, mongo.ErrNoDocuments) {
		log.Printf("report for %s: user was deleted, dropping it", msg.Prefs.UserID)
		_ = d.Ack(false)
		return
	}
	if err != nil {
		shared.Reject(d, fmt.Errorf("load user %s: %w", msg.Prefs.UserID, err))
		return
	}

	// Store before notifying. A retry upserts onto the same report_id, so it never duplicates.
	if err := a.storeReport(ctx, msg); err != nil {
		shared.Reject(d, fmt.Errorf("store report for %s: %w", msg.Prefs.UserID, err))
		return
	}

	plan := msg.Report.Weekend
	text := msg.Report.Summary
	if msg.Kind == shared.KindCheck {
		switch {
		case plan.Saturday.Date != user.LastWeekend:
			// A new weekend came into view (on Sunday, or before the user's first
			// report). The next daily report introduces it; a check never does.
			log.Printf("check for %s: weekend of %s not reported yet, staying quiet", msg.Prefs.UserID, plan.Saturday.Date)
			_ = d.Ack(false)
			return
		case plan.Verdict == user.LastVerdict:
			log.Printf("check for %s: no change (%s), staying quiet", msg.Prefs.UserID, plan.Verdict)
			_ = d.Ack(false)
			return
		}
		text = "Weekend update: the forecast changed.\n\n" + text
	}

	// After a save, confirm the settings first, so the report that follows makes
	// sense. It has its own message id, so a retry does not send it twice.
	if msg.Kind == shared.KindSaved {
		if err := a.notifier.Send(ctx, msg.ID+":saved", msg.Prefs, savedText(msg.Prefs)); err != nil {
			shared.Reject(d, err)
			return
		}
	}

	// Send first, then record what the user was told: if sending fails, the retry
	// still sees the old state and tries again, and the ledger skips channels already sent.
	if err := a.notifier.Send(ctx, msg.ID, msg.Prefs, text); err != nil {
		shared.Reject(d, err)
		return
	}
	if _, err := a.users.UpdateOne(ctx, bson.M{"user_id": msg.Prefs.UserID},
		bson.M{"$set": bson.M{"last_weekend": plan.Saturday.Date, "last_verdict": plan.Verdict}}); err != nil {
		shared.Reject(d, fmt.Errorf("save alert state for %s: %w", msg.Prefs.UserID, err))
		return
	}
	_ = d.Ack(false)
}

// savedText confirms a user's new settings.
func savedText(p shared.UserPreferences) string {
	return fmt.Sprintf("SwellWatch | Settings saved\n\n"+
		"You'll get a weekend update every day at %s, plus a message whenever the outlook changes.\n\n"+
		"Here's the latest:",
		p.DailyTimeText())
}

func (a *app) storeReport(ctx context.Context, msg shared.ReportMessage) error {
	doc := storedReport{
		ID:          msg.ID,
		UserID:      msg.Prefs.UserID,
		Kind:        msg.Kind,
		GeneratedAt: msg.Report.GeneratedAt,
		Report:      msg.Report,
	}
	if doc.GeneratedAt.IsZero() { // queued by an older surfservice
		doc.GeneratedAt = time.Now()
	}
	_, err := a.reports.UpdateOne(ctx,
		bson.M{"report_id": doc.ID},
		bson.M{"$setOnInsert": doc},
		options.Update().SetUpsert(true))
	return err
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// ---- Daily reports at each user's own time ----

// Daily reports go out at each user's own time, in their own time zone. Every
// user document carries next_daily_at, the next moment their report is due.
// Once a minute surfalert claims the users that are due and queues their reports.

// runDailyLoop queues due daily reports at the start of every minute until ctx ends.
func (a *app) runDailyLoop(ctx context.Context) {
	a.scheduleMissing(ctx, time.Now())
	for {
		a.queueDueReports(ctx, time.Now())
		wait := time.Until(time.Now().Truncate(time.Minute).Add(time.Minute))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// queueDueReports queues a daily report for every user whose time has come.
// A user is claimed by moving next_daily_at forward only if it still holds the
// value just read, so two surfalert instances never queue the same report, and
// a user who changes their time meanwhile is not sent one at the old time.
// A report that is late (surfalert was down at the time) goes out once, now.
func (a *app) queueDueReports(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cursor, err := a.users.Find(ctx, bson.M{"next_daily_at": bson.M{"$lte": now}})
	if err != nil {
		log.Printf("daily: find due users: %v", err)
		return
	}
	defer cursor.Close(ctx)

	for cursor.Next(ctx) {
		var u userDoc
		if err := cursor.Decode(&u); err != nil {
			log.Printf("daily: decode user: %v", err)
			continue
		}
		u.ApplyDefaults()
		next, err := u.NextDaily(now)
		if err != nil {
			// Stored data no longer validates; try again in a day rather than every minute.
			log.Printf("daily: %s has an invalid schedule (%v), retrying tomorrow", u.UserID, err)
			next = now.Add(24 * time.Hour)
		}
		res, err := a.users.UpdateOne(ctx,
			bson.M{"user_id": u.UserID, "next_daily_at": u.NextDailyAt},
			bson.M{"$set": bson.M{"next_daily_at": next}})
		if err != nil {
			log.Printf("daily: claim %s: %v", u.UserID, err)
			continue
		}
		if res.ModifiedCount == 0 {
			continue // claimed by another instance, or the user just changed their time
		}
		if err := a.publisher.PublishJSON(ctx, shared.RequestQueue, shared.Request{Kind: shared.KindDaily, Prefs: u.UserPreferences}); err != nil {
			// Give the claim back, so the next tick tries again.
			log.Printf("daily: enqueue %s: %v", u.UserID, err)
			_, _ = a.users.UpdateOne(ctx,
				bson.M{"user_id": u.UserID, "next_daily_at": next},
				bson.M{"$set": bson.M{"next_daily_at": u.NextDailyAt}})
			continue
		}
		log.Printf("daily: queued report for %s (%s %s), next at %s", u.UserID, u.NotifyAt, u.TimeZone, next.Format(time.RFC3339))
	}
}

// scheduleMissing gives users saved before per-user times existed their first next_daily_at.
func (a *app) scheduleMissing(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	missing := bson.M{"next_daily_at": bson.M{"$exists": false}}
	cursor, err := a.users.Find(ctx, missing)
	if err != nil {
		log.Printf("daily: find unscheduled users: %v", err)
		return
	}
	defer cursor.Close(ctx)
	for cursor.Next(ctx) {
		var u userDoc
		if err := cursor.Decode(&u); err != nil {
			continue
		}
		u.ApplyDefaults()
		next, err := u.NextDaily(now)
		if err != nil {
			log.Printf("daily: cannot schedule %s: %v", u.UserID, err)
			continue
		}
		if _, err := a.users.UpdateOne(ctx,
			bson.M{"user_id": u.UserID, "next_daily_at": bson.M{"$exists": false}},
			bson.M{"$set": bson.M{"next_daily_at": next}}); err == nil {
			log.Printf("daily: scheduled %s for %s", u.UserID, next.Format(time.RFC3339))
		}
	}
}

// ---- Delivery ledger ----

// mongoLedger records delivered (message, channel) pairs in the deliveries
// collection, which has a unique index on (message_id, channel).
type mongoLedger struct{ c *mongo.Collection }

func (l mongoLedger) Delivered(ctx context.Context, messageID, channel string) (bool, error) {
	err := l.c.FindOne(ctx, bson.M{"message_id": messageID, "channel": channel}).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	return err == nil, err
}

func (l mongoLedger) Record(ctx context.Context, messageID, channel string) error {
	_, err := l.c.InsertOne(ctx, bson.M{"message_id": messageID, "channel": channel, "sent_at": time.Now()})
	if mongo.IsDuplicateKeyError(err) {
		return nil
	}
	return err
}

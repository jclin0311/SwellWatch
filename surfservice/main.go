// surfservice consumes report requests, fetches surf conditions (cached in Redis
// per spot), checks the coming weekend against the user's ranges, and publishes
// the finished report back to surfalert. Every few hours it refreshes each spot
// and tells surfalert which spots' data changed (see "Forecast refresher" below). It also serves
// an internal HTTP API with the hour-by-hour forecast, which surfalert proxies.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // timezone data for slim containers

	"swellwatch/shared"
	"swellwatch/surfservice/fetch"
	"swellwatch/surfservice/weekend"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
)

func main() {
	rabbitURL := env("RABBITMQ_URL", "amqp://guest:guest@rabbitmq:5672/")
	redisAddr := env("REDIS_ADDR", "redis:6379")
	port := env("PORT", "8082")
	refreshInterval, err := time.ParseDuration(env("REFRESH_INTERVAL", "3h"))
	if err != nil || refreshInterval < time.Minute {
		log.Fatalf("invalid REFRESH_INTERVAL %q: must be a duration of at least 1m", env("REFRESH_INTERVAL", "3h"))
	}
	cacheTTL, err := time.ParseDuration(env("CACHE_TTL", "6h"))
	if err != nil {
		log.Fatalf("invalid CACHE_TTL: %v", err)
	}
	// The refresher keeps the cache warm; the TTL only matters if it stops.
	if cacheTTL <= refreshInterval {
		log.Fatalf("CACHE_TTL (%s) must be longer than REFRESH_INTERVAL (%s), or the cache empties between refreshes", cacheTTL, refreshInterval)
	}

	rdb := redis.NewClient(&redis.Options{Addr: redisAddr})
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		log.Fatalf("could not connect to Redis: %v", err)
	}
	defer rdb.Close()
	log.Println("connected to Redis")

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
	// Prefetch bounds how many requests are in flight at once.
	if err := consumeCh.Qos(10, 0, false); err != nil {
		log.Fatalf("set QoS: %v", err)
	}
	publisher, err := shared.NewPublisher(conn)
	if err != nil {
		log.Fatalf("open publish channel: %v", err)
	}
	shared.WatchConnection(conn, publisher)

	deliveries, err := consumeCh.Consume(shared.RequestQueue, "", false, false, false, false, nil)
	if err != nil {
		log.Fatalf("consume %s: %v", shared.RequestQueue, err)
	}
	log.Printf("connected to RabbitMQ, waiting on %s", shared.RequestQueue)

	fetcher := fetch.NewClient(rdb, cacheTTL)
	refreshCtx, stopRefresher := context.WithCancel(context.Background())
	defer stopRefresher()
	go runRefresher(refreshCtx, fetcher, publisher, refreshInterval)
	go func() {
		for d := range deliveries {
			go handle(d, fetcher, publisher)
		}
		// The connection dropped (broker restart, laptop sleep). There is no reconnect
		// logic, so exit and let Docker restart the service; otherwise it would keep
		// serving HTTP while silently ignoring every request.
		log.Fatal("RabbitMQ delivery channel closed; exiting so the service restarts")
	}()

	// Internal HTTP API. Not published by docker compose; only surfalert calls it.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /forecast/{spot_id}", forecastHandler(fetcher))
	mux.HandleFunc("POST /refresh/{spot_id}", refreshHandler(fetcher, publisher))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	server := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen on %s: %v", server.Addr, err)
		}
	}()
	log.Printf("surfservice HTTP listening on :%s", port)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("shutting down surfservice")
	stopRefresher()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	_ = server.Shutdown(shutdownCtx)
}

// GET /forecast/{spot_id}?swell_min_ft=&swell_max_ft=&wind_min_kt=&wind_max_kt=&tide_min_ft=&tide_max_ft=
// checks every upcoming hour and the coming weekend against the given ranges, so a
// client can chart the days and preview settings before saving them.
func forecastHandler(fetcher *fetch.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		spot, ok := shared.Spots[r.PathValue("spot_id")]
		if !ok {
			shared.WriteError(w, http.StatusNotFound, "unknown spot_id")
			return
		}
		prefs, err := shared.RangesFromQuery(r.URL.Query())
		if err != nil {
			shared.WriteError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		prefs.SpotID = spot.ID

		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		cond, err := fetcher.Conditions(ctx, spot)
		if err != nil {
			log.Printf("forecast for %s: %v", spot.ID, err)
			shared.WriteError(w, http.StatusBadGateway, "forecast data unavailable")
			return
		}
		loc, err := time.LoadLocation(spot.TZ)
		if err != nil {
			shared.WriteError(w, http.StatusInternalServerError, "bad spot time zone")
			return
		}
		now := time.Now().In(loc)

		shared.WriteJSON(w, http.StatusOK, shared.Forecast{
			Spot:      spot,
			FetchedAt: cond.FetchedAt,
			SwellFt:   prefs.SwellFt,
			WindKt:    prefs.WindKt,
			TideFt:    prefs.TideFt,
			Hours:     weekend.Hours(cond, prefs, now),
			Tides:     weekend.UpcomingTides(cond.Tides, now, 8),
			Weekend:   weekend.Plan(cond, prefs, now),
		})
	}
}

func handle(d amqp.Delivery, fetcher *fetch.Client, publisher *shared.Publisher) {
	var req shared.Request
	if err := json.Unmarshal(d.Body, &req); err != nil {
		log.Printf("malformed request, dead-lettering: %v", err)
		_ = d.Nack(false, false)
		return
	}
	spot, ok := shared.Spots[req.Prefs.SpotID]
	if !ok {
		log.Printf("unknown spot %q, dead-lettering", req.Prefs.SpotID)
		_ = d.Nack(false, false)
		return
	}
	// Users saved before the swell, wind and tide ranges existed have none stored.
	req.Prefs.ApplyDefaults()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	report, err := buildReport(ctx, fetcher, spot, req.Prefs)
	if err != nil {
		shared.Reject(d, fmt.Errorf("build report for %s: %w", req.Prefs.UserID, err))
		return
	}

	msg := shared.ReportMessage{ID: shared.NewID(), Kind: req.Kind, Prefs: req.Prefs, Report: report}
	if err := publisher.PublishJSON(ctx, shared.ReportQueue, msg); err != nil {
		shared.Reject(d, fmt.Errorf("publish report: %w", err))
		return
	}
	_ = d.Ack(false)
	log.Printf("%s report for %s at %s: weekend of %s is %s", req.Kind, req.Prefs.UserID, spot.ID, report.Weekend.Saturday.Date, report.Weekend.Verdict)
}

func buildReport(ctx context.Context, fetcher *fetch.Client, spot shared.Spot, prefs shared.UserPreferences) (shared.SurfReport, error) {
	cond, err := fetcher.Conditions(ctx, spot)
	if err != nil {
		return shared.SurfReport{}, err
	}
	loc, err := time.LoadLocation(spot.TZ)
	if err != nil {
		return shared.SurfReport{}, err
	}
	now := time.Now().In(loc)

	plan := weekend.Plan(cond, prefs, now)
	return shared.SurfReport{
		SpotID:      spot.ID,
		GeneratedAt: now,
		Weekend:     plan,
		Summary:     weekend.Summary(spot, prefs, plan),
	}, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// ---- Forecast refresher ----

// The refresher keeps every spot's forecast current. Every REFRESH_INTERVAL it
// fetches each spot from the APIs and compares the result with the cache. When a
// spot's data changed, the cache is replaced and a SpotUpdate goes to surfalert,
// which re-checks that spot's users right away; a user hears about it only if
// their weekend verdict changed. When nothing changed, the cache is only extended.

// runRefresher refreshes all spots now, then at every multiple of interval
// (00:00, 03:00, 06:00 UTC for 3h), until ctx ends.
func runRefresher(ctx context.Context, fetcher *fetch.Client, publisher *shared.Publisher, interval time.Duration) {
	log.Printf("refresher: every %s", interval)
	for {
		refreshAll(ctx, fetcher, publisher)
		wait := time.Until(time.Now().Truncate(interval).Add(interval))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func refreshAll(ctx context.Context, fetcher *fetch.Client, publisher *shared.Publisher) {
	for _, spot := range shared.Spots {
		_, _ = refreshSpot(ctx, fetcher, publisher, spot) // refreshSpot logs the outcome
	}
}

// refreshSpot re-fetches one spot and, if its data changed, tells surfalert. The
// scheduled refresher and a forced refresh (POST /refresh/{spot_id}) both go
// through here, so a change found either way reaches the spot's users.
func refreshSpot(ctx context.Context, fetcher *fetch.Client, publisher *shared.Publisher, spot shared.Spot) (changed bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	changed, err = fetcher.Refresh(ctx, spot)
	if err != nil {
		// The cached copy, if any, stays in use; the next refresh tries again.
		log.Printf("refresher: %s failed, keeping the cached forecast: %v", spot.ID, err)
		return false, err
	}
	if !changed {
		log.Printf("refresher: %s unchanged, cache extended", spot.ID)
		return false, nil
	}
	update := shared.SpotUpdate{SpotID: spot.ID, FetchedAt: time.Now()}
	if err := publisher.PublishJSON(ctx, shared.SpotUpdateQueue, update); err != nil {
		// Forget the fingerprint, so the next refresh announces the change again.
		fetcher.ForgetFingerprint(context.WithoutCancel(ctx), spot.ID)
		log.Printf("refresher: %s changed but the update could not be published, retrying next time: %v", spot.ID, err)
		return true, nil // the cache does hold the new data
	}
	log.Printf("refresher: %s changed, cache updated, users will be re-checked", spot.ID)
	return true, nil
}

// RefreshResult answers POST /refresh/{spot_id}.
type RefreshResult struct {
	Changed   bool      `json:"changed"`    // the fetched data differed from the cache, which now holds it
	CheckedAt time.Time `json:"checked_at"` // when the fetch finished
}

// POST /refresh/{spot_id} re-fetches a spot right away instead of waiting for
// the next scheduled refresh, however recently it was fetched. The cache is
// replaced only if the data changed, exactly as in a scheduled refresh.
func refreshHandler(fetcher *fetch.Client, publisher *shared.Publisher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		spot, ok := shared.Spots[r.PathValue("spot_id")]
		if !ok {
			shared.WriteError(w, http.StatusNotFound, "unknown spot_id")
			return
		}
		changed, err := refreshSpot(r.Context(), fetcher, publisher, spot)
		if err != nil {
			// Every source request was already retried; the cache is untouched.
			shared.WriteError(w, http.StatusGatewayTimeout, "the forecast sources did not respond after several retries")
			return
		}
		shared.WriteJSON(w, http.StatusOK, RefreshResult{Changed: changed, CheckedAt: time.Now()})
	}
}

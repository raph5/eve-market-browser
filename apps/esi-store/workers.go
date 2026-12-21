package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/VictoriaMetrics/metrics"
	emd "github.com/raph5/eve-market-dump"
)

var (
	orderStatus   = metrics.NewCounter("store_order_status_info")
	historyStatus = metrics.NewCounter("store_history_status_info")
)

type orderDump struct {
	time        time.Time // time at which the download started
	downloadEnd time.Time // time at which the download ended
	orders      []emd.Order
}

func orderWorker(
	ctx context.Context,
	ordersDumpCh chan<- orderDump,
	secrets *emd.ApiSecrets,
) {
	expiration := time.Now()
	forbiddenLocations := make(map[uint64]struct{})

	for {
		if err := ctx.Err(); err != nil {
			return
		}

		now := time.Now()
		timeToWait := expiration.Sub(now)
		if timeToWait > 0 {
			orderStatus.Set(1)
			log.Print("Order Worker: up to date")

			err := sleepWithContext(ctx, timeToWait)
			if err != nil {
				orderStatus.Set(0)
			}
			continue
		}
		orderStatus.Set(0)

		now = time.Now()
		log.Printf("Order Worker: orders download start")
		orders, err := emd.DownloadOrderDump(ctx)
		if err != nil {
			log.Printf("Order Worker Error: DownloadOrderDump: %v", err)
			continue
		}
		downloadEnd := time.Now()
		err = dbReplaceOrders(ctx, orders)
		if err != nil {
			log.Printf("Order Worker Error: dbReplaceOrders: %v", err)
			continue
		}
		err = dbSetTimeRecord(ctx, "OrdersValidity", now)
		if err != nil {
			log.Printf("Order Worker Error: dbSetTimeRecord: %v", err)
			continue
		}

		expiration = expiration.Add(OrderFetchingPeriod)
		log.Printf("Order Worker: orders download end")

		ordersDumpCh <- orderDump{now, downloadEnd, orders}

		activeMarkets := getActiveMarkets(orders)
		err = dbSetActiveMarkets(ctx, activeMarkets, now)
		if err != nil {
			log.Printf("Order Worker Error: dbSetActiveMarkets: %v", err)
			continue
		}

		knownLocations, err := dbGetKnownLocationMap(ctx)
		if err != nil {
			log.Printf("Order Worker Error: dbGetKnownLocationMap: %v", err)
			continue
		}
		unknownLocation := getUnknownLocations(orders, knownLocations, forbiddenLocations)
		if len(unknownLocation) > 0 {
			log.Printf("Order Worker: location download start")
			newLocations, newForbiddenLocations, err := emd.DownloadLocationDump(ctx, unknownLocation, secrets)
			for _, id := range newForbiddenLocations {
				forbiddenLocations[id] = struct{}{}
			}
			if err != nil {
				log.Printf("Order Worker Error: DownloadLocationDump: %v", err)
				continue
			}

			err = dbAddLocations(ctx, newLocations)
			if err != nil {
				log.Printf("Order Worker Error: dbAddLocations: %v", err)
				continue
			}
			log.Printf("Order Worker: location download end")
		}
	}
}

func tickMetricWorker(
	ctx context.Context,
	ordersDumpCh <-chan orderDump,
) {
	var oldOrderDump orderDump
	select {
	case oldOrderDump = <-ordersDumpCh:
	case <-ctx.Done():
		return
	}

	tickMetricMap := make(map[market]metric)
	hour := getHour(oldOrderDump.time)

	for {
		var newOrderDump orderDump
		select {
		case newOrderDump = <-ordersDumpCh:
		case <-ctx.Done():
			return
		}

		newHour := getHour(newOrderDump.time)
		if !hour.Equal(newHour) {
			err := dbAddTickMetricMap(ctx, hour, tickMetricMap)
			if err != nil {
				log.Printf("TickMetric Worker Error: dbAddTickMetrics: %v", err)
			} else {
				// the tick metrics stored so far cover the market up to the last
				// dump that went into the flushed map
				err = dbSetTimeRecord(ctx, "TickMetricValidity", oldOrderDump.time)
				if err != nil {
					log.Printf("TickMetric Worker Error: dbSetTimeRecord: %v", err)
				}
			}
			hour = newHour
			clear(tickMetricMap)
		}

		updateTickMeitrcMap(tickMetricMap, oldOrderDump.orders, newOrderDump.orders, newOrderDump.downloadEnd)
		oldOrderDump = newOrderDump
	}
}

func historyWorker(ctx context.Context) {
	// NOTE: It's ok to read the active markets list only once at the startup of
	// the worker because in practice, the store get's restarted every week. That
	// mean activeMarkets is never that much outdated
	activeMarkets, err := dbGetActiveMarkets(ctx)
	if err != nil {
		log.Printf("Hisotry Worker Error: initial dbGetActiveMarkets: %v", err)
		return
	}

	if len(activeMarkets) == 0 {
		sleepWithContext(ctx, 30*time.Minute)
		activeMarkets, err = dbGetActiveMarkets(ctx)
		if err != nil {
			log.Printf("Hisotry Worker Error: initial dbGetActiveMarkets: %v", err)
			return
		}
		if len(activeMarkets) == 0 {
			log.Printf("Hisotry Worker: Can't get active market list")
			return
		}
	}

	// last day stored in DB, zero if there is none
	var lastDay time.Time
	isEmpty, err := dbIsDayMetricTableEmpty(ctx)
	if err != nil {
		log.Printf("History Worker Error: dbIsDayMetricTableEmpty: %v", err)
		return
	}
	if !isEmpty {
		lastDay, err = dbGetDayMetricsLastDate(ctx)
		if err != nil {
			log.Printf("History Worker Error: dbGetDayMetricsLastDate: %v", err)
			return
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return
		}

		nextDay := lastDay.UTC().AddDate(0, 0, 1)
		timeToWait := time.Until(emd.HistoryAvailableAt(nextDay))
		if timeToWait > 0 {
			historyStatus.Set(1)
			log.Print("History Worker: up to date")

			err := sleepWithContext(ctx, timeToWait)
			if err == nil {
				historyStatus.Set(0)
			}
			continue
		}
		historyStatus.Set(0)

		newLastDay, err := updateDayMetrics(ctx, nextDay)
		if !newLastDay.IsZero() {
			lastDay = newLastDay
		}
		if err != nil {
			log.Printf("History Worker Error: %v", err)
			sleepWithContext(ctx, HistoryRetryPeriod)
		}
	}
}

// updateDayMetrics downloads and stores every available day starting from
// nextDay. It returns the last day stored, or a zero time if there is none.
// When it fails, some days may already have been stored.
func updateDayMetrics(ctx context.Context, nextDay time.Time) (time.Time, error) {
	activeMarkets, err := dbGetActiveMarkets(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("dbGetActiveMarkets: %w", err)
	}

	lastAvailableDay := emd.LastAvailableHistoryDay(time.Now())

	// Fast path: only one day is available
	if nextDay.Equal(lastAvailableDay) {
		log.Printf("History Worker: incremental download start")
		metrics, err := emd.DownloadHistoryDumpFast(ctx, activeMarkets, nextDay)
		if err != nil {
			return time.Time{}, fmt.Errorf("DownloadHistoryDumpFast: %w", err)
		}
		if len(metrics) == 0 {
			// Storing it would mark the day as done and we would never get its
			// data
			return time.Time{}, fmt.Errorf("no data for %s", nextDay.Format(time.DateOnly))
		}
		err = dbAddDayMetrics(ctx, nextDay, appendGlobalMetrics(metrics))
		if err != nil {
			return time.Time{}, fmt.Errorf("dbAddDayMetrics: %w", err)
		}
		log.Printf("History Worker: incremental download end")
		return nextDay, nil
	}

	// Slow path: multiple days are available
	log.Printf("History Worker: catch up download start")
	snapshot, err := emd.DownloadHistoryDumpSlow(ctx, activeMarkets, nextDay, lastAvailableDay)
	if err != nil {
		return time.Time{}, fmt.Errorf("DownloadHistoryDumpSlow: %w", err)
	}
	defer func() {
		err := snapshot.Close()
		if err != nil {
			log.Printf("History Worker Error: closing snapshot: %v", err)
		}
	}()
	if len(snapshot.Dates) == 0 {
		return time.Time{}, fmt.Errorf("no data since %s", nextDay.Format(time.DateOnly))
	}
	log.Printf("History Worker: catch up download processing")

	// Dates are stored from the oldest to the newest, so if we get interrupted
	// the next catch up starts from where we stopped
	var lastDay time.Time
	for _, date := range snapshot.Dates {
		metrics, err := snapshot.GetHistoryDataForDay(ctx, date)
		if err != nil {
			return lastDay, fmt.Errorf("GetHistoryDataForDay: %w", err)
		}
		err = dbAddDayMetrics(ctx, date, appendGlobalMetrics(metrics))
		if err != nil {
			return lastDay, fmt.Errorf("dbAddDayMetrics: %w", err)
		}
		lastDay = date
	}
	log.Printf("History Worker: catch up download end")
	return lastDay, nil
}

func apiWorker(ctx context.Context, socketPath string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/order", apiOrderHandler)
	mux.HandleFunc("/day-metric", apiDayMetricHandler)
	mux.HandleFunc("/tick-metric", apiTickMetricHandler)
	mux.HandleFunc("/preview-metric", apiPreviewMetricHandler)
	mux.HandleFunc("/volume", apiVolumeHandler)

	_, err := os.Stat(socketPath)
	if err == nil {
		err = os.Remove(socketPath)
		if err != nil {
			log.Printf("Api Worker Error: %v", err)
			return
		}
	}

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		log.Printf("Api Worker Error: %v", err)
		return
	}
	defer listener.Close()

	errCh := make(chan error)
	server := http.Server{
		Handler: mux,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}

	go func() {
		log.Printf("Api Worker: listening on %s", socketPath)
		err := server.Serve(listener)
		if err != nil {
			errCh <- err
			return
		}
	}()

	select {
	case <-ctx.Done():
	case err = <-errCh:
		log.Printf("Api Worker Error: %v", err)
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	err = os.Remove(socketPath)
	if err != nil {
		log.Printf("Api Worker Error: %v", err)
	}
	err = server.Shutdown(shutdownCtx)
	if err != nil {
		log.Printf("Api Worker Error: %v", err)
	}
}

func victoriaMetricsWorker(ctx context.Context) {
	errCh := make(chan error)
	mux := http.NewServeMux()
	server := &http.Server{
		Addr:    ":2112",
		Handler: mux,
	}

	mux.HandleFunc("/metrics", func(w http.ResponseWriter, req *http.Request) {
		metrics.WritePrometheus(w, true)
	})

	go func() {
		log.Printf("VictoriaMetrics Worker: listening on port %s", server.Addr)
		err := server.ListenAndServe()
		if err != nil {
			errCh <- err
			return
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		log.Printf("VictoriaMetrics Worker Error: %v", err)
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	err := server.Shutdown(shutdownCtx)
	if err != nil {
		log.Printf("VictoriaMetrics Worker Error: %v", err)
	}
}

func getHour(now time.Time) time.Time {
	utc := now.UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day(), utc.Hour(), 0, 0, 0, utc.Location())
}

func getActiveMarkets(orders []emd.Order) []emd.HistoryMarket {
	activeMarketsMap := make(map[emd.HistoryMarket]struct{}, 350_000)
	activeMarkets := make([]emd.HistoryMarket, 0, 350_000)
	for _, o := range orders {
		market := emd.HistoryMarket{RegionId: o.RegionId, TypeId: o.TypeId}
		if _, ok := activeMarketsMap[market]; !ok {
			activeMarketsMap[market] = struct{}{}
			activeMarkets = append(activeMarkets, market)
		}
	}
	return activeMarkets
}

func getUnknownLocations(orders []emd.Order, knownLocations map[uint64]struct{}, forbiddenLocations map[uint64]struct{}) []uint64 {
	unknownLocations := make([]uint64, 0, 32)
	for _, o := range orders {
		if _, known := knownLocations[o.LocationId]; known {
			continue
		}
		if _, forbidden := forbiddenLocations[o.LocationId]; forbidden {
			continue
		}
		if slices.Contains(unknownLocations, o.LocationId) {
			continue
		}
		unknownLocations = append(unknownLocations, o.LocationId)
	}
	return unknownLocations
}

func appendGlobalMetrics(metrics []emd.HistoryDay) []emd.HistoryDay {
	globalMetricMap := make(map[uint64]emd.HistoryDay)
	for _, day := range metrics {
		gDay, ok := globalMetricMap[day.TypeId]
		if ok {
			if day.Volume > 0 {
				gDay.Average = (gDay.Average*float64(gDay.Volume) + day.Average*float64(day.Volume)) /
					float64(gDay.Volume+day.Volume)
				if gDay.Volume == 0 {
					gDay.Lowest = day.Lowest
					gDay.Highest = day.Highest
				} else {
					gDay.Lowest = min(gDay.Lowest, day.Lowest)
					gDay.Highest = max(gDay.Highest, day.Highest)
				}
			}
			gDay.OrderCount += day.OrderCount
			gDay.Volume += day.Volume
			globalMetricMap[day.TypeId] = gDay
		} else {
			day.RegionId = 0
			globalMetricMap[day.TypeId] = day
		}
	}
	for typeId := range globalMetricMap {
		metrics = append(metrics, globalMetricMap[typeId])
	}
	return metrics
}

func sleepWithContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		if !timer.Stop() {
			<-timer.C
		}
		return ctx.Err()
	}
}

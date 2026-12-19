package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/VictoriaMetrics/metrics"
)

const esiHost = "esi.evetech.net"

var (
	esiRequestSuccess = metrics.NewCounter(`store_esi_request_total{result="success"}`)
	esiRequestError   = metrics.NewCounter(`store_esi_request_total{result="error"}`)
)

// esiMetricsTransport counts the requests sent to the ESI and their errors. Each
// retry counts as a request.
// NOTE: eve-market-dump uses http.DefaultTransport, so this transport needs to
// be installed there.
type esiMetricsTransport struct {
	next http.RoundTripper
}

func (t *esiMetricsTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.next.RoundTrip(request)
	if request.URL.Host != esiHost {
		return response, err
	}

	if err != nil {
		// The store is stopping, this is not an error
		if errors.Is(request.Context().Err(), context.Canceled) {
			return response, err
		}
		var netError net.Error
		if errors.As(err, &netError) && netError.Timeout() {
			reportEsiError("timeout")
		} else {
			reportEsiError("network")
		}
	} else if response.StatusCode >= 400 {
		reportEsiError(fmt.Sprint(response.StatusCode))
	} else {
		esiRequestSuccess.Inc()
	}
	return response, err
}

// code is either the http status code, "timeout" or "network"
func reportEsiError(code string) {
	esiRequestError.Inc()
	metrics.GetOrCreateCounter(fmt.Sprintf(`store_esi_error_total{code="%s"}`, code)).Inc()
}

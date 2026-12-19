package main

import (
	"time"

	emd "github.com/raph5/eve-market-dump"
)

type metric struct {
	average float64
	volume  uint64
}

type market struct {
	typeId     uint64
	locationId uint64
	isBuyOrder bool
}

// newOrdersTime must be a time at which every order of newOrders had been
// fetched (i.e. the end of the download). It is used to tell apart orders that
// vanished because they expired from orders that vanished because they were
// completed.
func updateTickMeitrcMap(tickMetricMap map[market]metric, oldOrders []emd.Order, newOrders []emd.Order, newOrdersTime time.Time) {
	type orderFingerPrint struct {
		orderId     uint64
		locationId  uint64
		isBuyOrder  bool
		volumeTotal uint64
	}
	newOrderByFingerPrint := make(map[orderFingerPrint]*emd.Order)
	for i := range newOrders {
		fingerPrint := orderFingerPrint{
			orderId:     newOrders[i].OrderId,
			locationId:  newOrders[i].LocationId,
			isBuyOrder:  newOrders[i].IsBuyOrder,
			volumeTotal: newOrders[i].VolumeTotal,
		}
		newOrderByFingerPrint[fingerPrint] = &newOrders[i]
	}

	for _, o := range oldOrders {
		if o.VolumeRemain == 0 {
			continue
		}
		fingerPrint := orderFingerPrint{
			orderId:     o.OrderId,
			locationId:  o.LocationId,
			isBuyOrder:  o.IsBuyOrder,
			volumeTotal: o.VolumeTotal,
		}
		newO, ok := newOrderByFingerPrint[fingerPrint]
		if ok && newO.VolumeRemain < o.VolumeRemain { // order used
			market := market{o.TypeId, o.LocationId, o.IsBuyOrder}
			volume := o.VolumeRemain - newO.VolumeRemain
			var price float64
			if o.IsBuyOrder {
				price = max(o.Price, newO.Price)
			} else {
				price = min(o.Price, newO.Price)
			}

			tickMetric, ok := tickMetricMap[market]
			if ok {
				tickMetricMap[market] = metric{
					average: (tickMetric.average*float64(tickMetric.volume) + price*float64(volume)) /
						float64(tickMetric.volume+volume),
					volume: tickMetric.volume + volume,
				}
			} else {
				tickMetricMap[market] = metric{price, volume}
			}
		} else if !ok && !isOrderExpired(&o, newOrdersTime) { // order complited
			// NOTE: cancelled orders also end up here and are counted as completed.
			// This can be a problem with buy orders that have a huge volume and
			// an absurdly low price (e.g. 100M PLEX at 0.01 ISK): a single one is
			// enough to make the average buy price collapse. If it happens too
			// often, we could ignore the vanished buy orders whose price is below
			// a tenth of the best buy price for the same type and region.
			market := market{o.TypeId, o.LocationId, o.IsBuyOrder}

			tickMetric, ok := tickMetricMap[market]
			if ok {
				tickMetricMap[market] = metric{
					average: (tickMetric.average*float64(tickMetric.volume) + o.Price*float64(o.VolumeRemain)) /
						float64(tickMetric.volume+o.VolumeRemain),
					volume: tickMetric.volume + o.VolumeRemain,
				}
			} else {
				tickMetricMap[market] = metric{o.Price, o.VolumeRemain}
			}
		}
	}
}

// isOrderExpired reports whether the order reached the end of its duration
// before t. Expired orders disappear from the market without being traded.
func isOrderExpired(o *emd.Order, t time.Time) bool {
	expiration := int64(o.Issued) + int64(o.Duration)*24*60*60
	return expiration <= t.Unix()
}

package metrics

import "go.opentelemetry.io/otel/metric"

var meter metric.Meter

func SetMeter(m metric.Meter) { meter = m }

func Meter() metric.Meter { return meter }

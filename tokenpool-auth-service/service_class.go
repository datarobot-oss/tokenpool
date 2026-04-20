package main

// ServiceClass is the normalized admission class used internally by the community
// auth service. The full four-class CRD enum is collapsed to two classes that
// cover the community admission behavior:
//
//   - classGuaranteed: reserved capacity. Always admitted up to the per-entitlement
//     concurrency limit; pool capacity is not re-checked at the auth hot path
//     because the lease pod already reserved it through the virtual node.
//   - classSpot: opportunistic. Admitted only while guaranteed + spot in-flight
//     is below pool capacity, and only up to the per-entitlement concurrency
//     limit. Throttled with HTTP 429 + Retry-After otherwise.
//
// The CRD schema ships with four values (dedicated, guaranteed, elastic, spot).
// The community build normalizes dedicated and elastic to guaranteed because
// neither the dedicated reservation + burst semantics nor the elastic debt-based
// shrinkage semantics are implemented here; both degrade to a safer, simpler
// "reserved" behavior. An unrecognized class defaults to guaranteed.
type ServiceClass string

const (
	classGuaranteed ServiceClass = "guaranteed"
	classSpot       ServiceClass = "spot"
)

func normalizeServiceClass(raw string) ServiceClass {
	switch raw {
	case "spot", "preemptible":
		return classSpot
	case "guaranteed", "dedicated", "elastic", "":
		return classGuaranteed
	default:
		return classGuaranteed
	}
}

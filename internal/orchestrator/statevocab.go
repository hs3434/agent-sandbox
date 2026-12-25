package orchestrator

// CompanionState vocabulary — single source of truth between the adapter
// that produces it (cmd/sandboxd remoteMachine.CompanionState) and every
// consumer (backgroundReconcilePass, machineMode / face probes).
//
// String drift here already cost a production incident (2026-12-25):
// backgroundReconcilePass compared against "connected" — a value
// CompanionState never returns — so healthy active machines had their
// running rows frozen offline every 2min tick. Constants make that class
// a compile-time error instead of a prod finding.
const (
	CompanionStateActive = "active" // ping OK, proto matches
	CompanionStateStale  = "stale"  // ping OK, old proto (deployer swap due)
	CompanionStateDown   = "down"   // ping failed
	CompanionStateParked = "parked" // machine_disconnect / idle park
	CompanionStateAbsent = "absent" // no companion channel wired
)

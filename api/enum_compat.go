package api

// Compatibility aliases for the enum constant names used by the handlers.
// Adding GameStatus IN_PROGRESS makes it collide with EventStatus IN_PROGRESS,
// so oapi-codegen prefixes both enum sets; these aliases keep the rest of the
// handler and test code on the original names.
const (
	FINALIZED  = EventStatusFINALIZED
	INPROGRESS = EventStatusINPROGRESS
	OPENED     = EventStatusOPENED
)

const (
	BYE           = GameStatusBYE
	CANCELLED     = GameStatusCANCELLED
	COMPLETED     = GameStatusCOMPLETED
	DOUBLEFORFEIT = GameStatusDOUBLEFORFEIT
	FORFEIT       = GameStatusFORFEIT
	SCHEDULED     = GameStatusSCHEDULED
)

package circuits

import "fmt"

type ErrorReason string

const (
	REASON_FAILED_TO_TRANSLATE_TO_DB_MODEL ErrorReason = "FAILED_TO_TRANSLATE_TO_DB_MODEL"
	REASON_FAILED_TO_WRITE                 ErrorReason = "FAILED_TO_WRITE"
	REASON_CIRCUIT_DOES_NOT_EXIST          ErrorReason = "CIRCUIT_DOES_NOT_EXIST"
	REASON_MEMBER_EVENT_ALREADY_EXISTS     ErrorReason = "MEMBER_EVENT_ALREADY_EXISTS"
	REASON_MEMBER_EVENT_DOES_NOT_EXIST     ErrorReason = "MEMBER_EVENT_DOES_NOT_EXIST"
	REASON_EVENT_ALREADY_IN_CIRCUIT        ErrorReason = "EVENT_ALREADY_IN_CIRCUIT"
	REASON_VERSION_CONFLICT                ErrorReason = "VERSION_CONFLICT"
	REASON_FAILED_TO_FETCH                 ErrorReason = "FAILED_TO_FETCH"
	REASON_INVALID_CIRCUIT                 ErrorReason = "INVALID_CIRCUIT"
	REASON_TIMEOUT                         ErrorReason = "TIMEOUT"
)

type Error struct {
	Reason  ErrorReason
	Message string
	Cause   error
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%s: %s.", e.Reason, e.Message)
	if e.Cause != nil {
		s += fmt.Sprintf(" Cause: %s", e.Cause)
	}
	return s
}

func (e *Error) Unwrap() error {
	return e.Cause
}

func newCircuitError(reason ErrorReason, message string, cause error) *Error {
	return &Error{
		Reason:  reason,
		Message: message,
		Cause:   cause,
	}
}

func NewFailedToWriteError(message string, cause error) *Error {
	return newCircuitError(REASON_FAILED_TO_WRITE, message, cause)
}

func NewFailedToTranslateToDBModelError(message string, cause error) *Error {
	return newCircuitError(REASON_FAILED_TO_TRANSLATE_TO_DB_MODEL, message, cause)
}

func NewCircuitDoesNotExistError(message string, cause error) *Error {
	return newCircuitError(REASON_CIRCUIT_DOES_NOT_EXIST, message, cause)
}

func NewMemberEventAlreadyExistsError(message string, cause error) *Error {
	return newCircuitError(REASON_MEMBER_EVENT_ALREADY_EXISTS, message, cause)
}

func NewMemberEventDoesNotExistError(message string, cause error) *Error {
	return newCircuitError(REASON_MEMBER_EVENT_DOES_NOT_EXIST, message, cause)
}

func NewEventAlreadyInCircuitError(message string, cause error) *Error {
	return newCircuitError(REASON_EVENT_ALREADY_IN_CIRCUIT, message, cause)
}

func NewVersionConflictError(message string, cause error) *Error {
	return newCircuitError(REASON_VERSION_CONFLICT, message, cause)
}

func NewFailedToFetchError(message string, cause error) *Error {
	return newCircuitError(REASON_FAILED_TO_FETCH, message, cause)
}

func NewInvalidCircuitError(message string, cause error) *Error {
	return newCircuitError(REASON_INVALID_CIRCUIT, message, cause)
}

func NewTimeoutError(message string) *Error {
	return newCircuitError(REASON_TIMEOUT, message, nil)
}

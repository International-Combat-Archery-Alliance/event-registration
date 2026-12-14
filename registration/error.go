package registration

import (
	"fmt"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
)

type ErrorReason string

const (
	REASON_FAILED_TO_TRANSLATE_TO_DB_MODEL ErrorReason = "FAILED_TO_TRANSLATE_TO_DB_MODEL"
	REASON_FAILED_TO_WRITE                 ErrorReason = "FAILED_TO_WRITE"
	REASON_REGISTRATION_DOES_NOT_EXIST     ErrorReason = "REGISTRATION_DOES_NOT_EXIST"
	REASON_REGISTRATION_ALREADY_EXISTS     ErrorReason = "REGISTRATION_ALREADY_EXISTS"
	REASON_FAILED_TO_FETCH                 ErrorReason = "FAILED_TO_FETCH"
	REASON_INVALID_CURSOR                  ErrorReason = "INVALID_CURSOR"
	REASON_ASSOCIATED_EVENT_DOES_NOT_EXIST ErrorReason = "ASSOCIATED_EVENT_DOES_NOT_EXIST"
	REASON_UNKNOWN_REGISTRATION_TYPE       ErrorReason = "UNKNOWN_REGISTRATION_TYPE"
	REASON_TEAM_SIZE_NOT_ALLOWED           ErrorReason = "TEAM_SIZE_NOT_ALLOWED"
	REASON_NOT_ALLOWED_TO_SIGN_UP_AS_TYPE  ErrorReason = "NOT_ALLOWED_TO_SIGN_UP_AS_TYPE"
	REASON_REGISTRATION_IS_CLOSED          ErrorReason = "REGISTRATION_IS_CLOSED"
	REASON_REGISTRATION_NOT_OPEN           ErrorReason = "REGISTRATION_NOT_OPEN"
	REASON_TIMEOUT                         ErrorReason = "TIMEOUT"
	REASON_FAILED_TO_CREATE_CHECKOUT       ErrorReason = "FAILED_TO_CREATE_CHECKOUT"
	REASON_PAYMENT_MISSING_METADATA        ErrorReason = "PAYMENT_MISSING_METADATA"
	REASON_INVALID_PAYMENT_METADATA        ErrorReason = "INVALID_PAYMENT_METADATA"
	REASON_REGISTRATION_EXPIRED            ErrorReason = "REGISTRATION_EXPIRED"
	REASON_WRONG_TRANSACTION_TYPE          ErrorReason = "WRONG_TRANSACTION_TYPE"
)

type Error struct {
	Reason  ErrorReason
	Message string
	Cause   error
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s. Cause: %s", e.Reason, e.Message, e.Cause)
}

func (e *Error) Unwrap() error {
	return e.Cause
}

func newRegistrationError(reason ErrorReason, message string, cause error) *Error {
	return &Error{
		Reason:  reason,
		Message: message,
		Cause:   cause,
	}
}

func NewFailedToWriteError(message string, cause error) *Error {
	return newRegistrationError(REASON_FAILED_TO_WRITE, message, cause)
}

func NewFailedToTranslateToDBModelError(message string, cause error) *Error {
	return newRegistrationError(REASON_FAILED_TO_TRANSLATE_TO_DB_MODEL, message, cause)
}

func NewRegistrationAlreadyExistsError(message string, cause error) *Error {
	return newRegistrationError(REASON_REGISTRATION_ALREADY_EXISTS, message, cause)
}

func NewRegistrationDoesNotExistsError(message string, cause error) *Error {
	return newRegistrationError(REASON_REGISTRATION_DOES_NOT_EXIST, message, cause)
}

func NewFailedToFetchError(message string, cause error) *Error {
	return newRegistrationError(REASON_FAILED_TO_FETCH, message, cause)
}

func NewInvalidCursorError(message string, cause error) *Error {
	return newRegistrationError(REASON_INVALID_CURSOR, message, cause)
}

func NewAssociatedEventDoesNotExistError(message string, cause error) *Error {
	return newRegistrationError(REASON_ASSOCIATED_EVENT_DOES_NOT_EXIST, message, cause)
}

func NewUnknownRegistrationTypeError(message string) *Error {
	return newRegistrationError(REASON_UNKNOWN_REGISTRATION_TYPE, message, nil)
}

func NewTeamSizeNotAllowedError(teamSize, minSize, maxSize int) *Error {
	return newRegistrationError(REASON_TEAM_SIZE_NOT_ALLOWED, fmt.Sprintf("Team size must be within %d and %d. Size is %d", minSize, maxSize, teamSize), nil)
}

func NewNotAllowedToSignUpAsTypeError(regType events.RegistrationType) *Error {
	return newRegistrationError(REASON_NOT_ALLOWED_TO_SIGN_UP_AS_TYPE, fmt.Sprintf("Not allowed to sign up for event as type: %s", regType), nil)
}

func NewRegistrationIsClosedError(closedAt time.Time) *Error {
	return newRegistrationError(REASON_REGISTRATION_IS_CLOSED, fmt.Sprintf("Past registration closed at time for this event: %s", closedAt), nil)
}

func NewRegistrationNotOpenError(opensAt time.Time) *Error {
	return newRegistrationError(REASON_REGISTRATION_NOT_OPEN, fmt.Sprintf("Registration has not opened yet for this event: opens %s", opensAt), nil)
}

func NewTimeoutError(message string) *Error {
	return newRegistrationError(REASON_TIMEOUT, message, nil)
}

func NewFailedToCreateCheckoutError(message string, cause error) *Error {
	return newRegistrationError(REASON_FAILED_TO_CREATE_CHECKOUT, message, cause)
}

func NewPaymentMissingMetadataError(key string) *Error {
	return newRegistrationError(REASON_PAYMENT_MISSING_METADATA, fmt.Sprintf("Missing key %q from payment metadata", key), nil)
}

func NewInvalidPaymentMetadata(message string, cause error) *Error {
	return newRegistrationError(REASON_INVALID_PAYMENT_METADATA, message, cause)
}

func NewRegistrationExpiredError(message string, cause error) *Error {
	return newRegistrationError(REASON_REGISTRATION_EXPIRED, message, cause)
}

func NewWrongTransactionTypeError(message string) *Error {
	return newRegistrationError(REASON_WRONG_TRANSACTION_TYPE, message, nil)
}

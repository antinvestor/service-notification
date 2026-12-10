package client

import (
	"errors"
	"fmt"
	"net/http"
)

// Meta Cloud API error codes the integration reacts to. See
// https://developers.facebook.com/docs/whatsapp/cloud-api/support/error-codes
const (
	codeAuthException          = 0
	codeAPIUnknown             = 1
	codeAPIService             = 2
	codePermissionDenied       = 10
	codeParameterInvalid       = 100
	codeAccessTokenExpired     = 190
	codeThroughputLimit        = 130429
	codeGenericUserError       = 131000
	codeParameterMissing       = 131008
	codeParameterValueInvalid  = 131009
	codeServiceUnavailable     = 131016
	codeRecipientIncapable     = 131026
	codeMessageUndeliverable   = 131047
	codeSpamRateLimit          = 131048
	codePairRateLimit          = 131056
	codeTemplateParamMissing   = 132000
	codeTemplateNotFound       = 132001
	codeTemplateTextTooLong    = 132005
	codeTemplatePolicy         = 132007
	codeTemplateParamsInvalid  = 132012
	codeTemplatePaused         = 132015
	codeTemplateDisabled       = 132016
	codeReEngagementRequired   = 131047
	codeBusinessRateLimit      = 80007
	codeExperimentalRestricted = 131030
	// codeMarketingOptOut: the user stopped marketing messages from the business. Final;
	// another channel must not be tried in its place.
	codeMarketingOptOut = 131050
)

// FallbackChannel is the channel a WhatsApp delivery failure can be retried on. The
// core prefers the recipient's email address over it when the profile has one.
const FallbackChannel = "sms"

// ErrTemplateUnusable marks a notification whose WhatsApp template could not be built
// (an invalid definition, or a parameter missing from the payload). Meta would reject
// it, so the message is handed to the fallback channel instead of being dropped.
var ErrTemplateUnusable = errors.New("whatsapp template unusable")

// SendError is a failed Cloud API request classified for the queue worker.
type SendError struct {
	HTTPStatus int
	Code       int
	Subcode    int
	Type       string
	Message    string
	Details    string
	TraceID    string
}

func (e *SendError) Error() string {
	if e.Details != "" {
		return fmt.Sprintf("whatsapp api %d (code %d): %s: %s", e.HTTPStatus, e.Code, e.Message, e.Details)
	}
	return fmt.Sprintf("whatsapp api %d (code %d): %s", e.HTTPStatus, e.Code, e.Message)
}

// Retriable reports whether re-sending the same message later may succeed.
func (e *SendError) Retriable() bool {
	if e.MarketingOptOut() {
		return false
	}
	switch e.Code {
	case codeThroughputLimit, codePairRateLimit, codeSpamRateLimit, codeBusinessRateLimit,
		codeAPIUnknown, codeAPIService, codeGenericUserError, codeServiceUnavailable:
		return true
	}
	if e.Code == 0 && e.HTTPStatus >= http.StatusInternalServerError {
		return true
	}
	return e.HTTPStatus == http.StatusTooManyRequests
}

// Fallback returns the channel to retry on when WhatsApp cannot carry the message: the
// recipient has no WhatsApp account, a free-form message fell outside the customer
// service window (131047), or the template is missing, not approved, paused, disabled
// or does not match what Meta approved (132xxx). Empty when falling back would not help.
func (e *SendError) Fallback() string {
	switch e.Code {
	case codeRecipientIncapable, codeMessageUndeliverable,
		codeTemplateParamMissing, codeTemplateNotFound, codeTemplateTextTooLong, codeTemplatePolicy,
		codeTemplateParamsInvalid, codeTemplatePaused, codeTemplateDisabled:
		return FallbackChannel
	}
	return ""
}

// MarketingOptOut reports that the recipient stopped marketing messages (131050): the
// send failed permanently and must not fall back to another channel.
func (e *SendError) MarketingOptOut() bool {
	return e.Code == codeMarketingOptOut
}

// Credential reports auth/permission failures that need operator attention rather than
// retries; the cached credentials are dropped so a rotated token is picked up.
func (e *SendError) Credential() bool {
	switch e.Code {
	case codeAuthException, codePermissionDenied, codeAccessTokenExpired:
		return e.HTTPStatus == http.StatusUnauthorized || e.HTTPStatus == http.StatusForbidden || e.Code != codeAuthException
	}
	return e.HTTPStatus == http.StatusUnauthorized
}

// StatusFallback maps a webhook "failed" status error code to a fallback channel.
func StatusFallback(code int) string {
	return (&SendError{Code: code}).Fallback()
}

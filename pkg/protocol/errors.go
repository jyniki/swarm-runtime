package protocol

import (
	"strings"
)

const (
	CodeBadRequest          = "bad_request"
	CodeUnauthorized        = "unauthorized"
	CodeContractMismatch    = "contract_mismatch"
	CodeInstanceMismatch    = "instance_mismatch"
	CodeNotFound            = "not_found"
	CodeConflict            = "conflict"
	CodeAuthorizationDenied = "authorization_denied"
	CodeStaleRevision       = "stale_revision"
	CodeUnknownReceipt      = "unknown_receipt"
	CodeProjectIdentity     = "project_identity_mismatch"
	CodeBudgetExhausted     = "budget_exhausted"
	CodeDeliveryUnverified  = "delivery_not_verified"
	CodeUnavailable         = "unavailable"
	CodeInternal            = "internal_error"
)

// Error is the stable machine-readable error projection used by HTTP clients.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"error"`
}

func (e Error) Error() string { return e.Message }

// ClassifyError maps existing domain errors to stable public codes. The domain
// error text remains available as the human-readable message.
func ClassifyError(err error) string {
	if err == nil {
		return ""
	}
	s := strings.ToLower(err.Error())
	switch {
	case strings.Contains(s, "unauthorized") || strings.Contains(s, "forbidden"):
		return CodeUnauthorized
	case strings.Contains(s, "protocol") || strings.Contains(s, "format mismatch") || strings.Contains(s, "contract"):
		return CodeContractMismatch
	case strings.Contains(s, "instance"):
		return CodeInstanceMismatch
	case strings.Contains(s, "not found") || strings.Contains(s, "unbound"):
		return CodeNotFound
	case strings.Contains(s, "authorization") || strings.Contains(s, "grant") || strings.Contains(s, "not allowed"):
		return CodeAuthorizationDenied
	case strings.Contains(s, "stale") || strings.Contains(s, "revision") || strings.Contains(s, "epoch"):
		return CodeStaleRevision
	case strings.Contains(s, "receipt"):
		return CodeUnknownReceipt
	case strings.Contains(s, "project identity") || strings.Contains(s, "checkout") || strings.Contains(s, "git root"):
		return CodeProjectIdentity
	case strings.Contains(s, "idempotency key reused"):
		return CodeConflict
	case strings.HasSuffix(s, "budget exhausted") || strings.HasSuffix(s, "quota exhausted"):
		return CodeBudgetExhausted
	case strings.Contains(s, "delivery") || strings.Contains(s, "patch") || strings.Contains(s, "verification"):
		return CodeDeliveryUnverified
	case strings.Contains(s, "invalid") || strings.Contains(s, "required") || strings.Contains(s, "malformed"):
		return CodeBadRequest
	default:
		return CodeInternal
	}
}

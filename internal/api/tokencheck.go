package api

import (
	"errors"
	"strings"

	"github.com/Telmate/proxmox-api-go/proxmox"
)

// errTokenForm never quotes the input: it is a secret.
var errTokenForm = errors.New("the API token must have the form user@realm!tokenid=secret")

// ValidateToken checks an API token with the same parser the client
// uses when it connects, so a token accepted here is one New accepts.
func ValidateToken(s string) error {
	if strings.ContainsAny(s, " \t\r\n") {
		return errTokenForm
	}
	var token proxmox.ApiToken
	if err := token.Parse(s); err != nil {
		return errTokenForm
	}
	return nil
}

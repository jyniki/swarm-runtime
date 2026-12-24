package integrations

import _ "embed"

//go:embed gateway_check.py
var diagnostic string

func GatewayCheck() string { return diagnostic }

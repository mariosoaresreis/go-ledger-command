package docs

import _ "embed"

//go:embed command_openapi.json
var commandOpenAPI []byte

func CommandOpenAPI() []byte {
	return commandOpenAPI
}


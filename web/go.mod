// This module boundary keeps the repository root's ./... patterns (go vet,
// go test) from walking into web/node_modules, which ships an unrelated Go
// helper package. The web app itself contains no Go code.
module node-agent/web

go 1.26.3

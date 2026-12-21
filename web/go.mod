// This file keeps web/ out of the afm module: some npm packages ship Go
// files under node_modules, which `go test ./...` and the linter would
// otherwise build, lint and count towards coverage.
module github.com/DesiPwr/agenticforeman/web

go 1.25

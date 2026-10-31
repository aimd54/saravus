module github.com/aimd54/saravus

// Minor only, no patch: setup-go installs exactly what this names, so a
// pinned patch builds every release on that patch until someone notices.
go 1.27.0

// npm packages sometimes ship Go files; none of them belongs to this module.
ignore ./web/node_modules

require github.com/spf13/cobra v1.10.2

require (
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/spf13/pflag v1.0.9 // indirect
)

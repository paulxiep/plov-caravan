module github.com/paulxiep/caravan/conformance

go 1.26

require (
	github.com/paulxiep/caravan v0.0.0
	github.com/paulxiep/caravan/conformance/wire v0.0.0
	github.com/paulxiep/caravan/rpc/go v0.0.0
)

require (
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3 // indirect
	golang.org/x/text v0.25.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace (
	github.com/paulxiep/caravan => ../
	github.com/paulxiep/caravan/conformance/wire => ./wire
	github.com/paulxiep/caravan/rpc/go => ../rpc/go
)

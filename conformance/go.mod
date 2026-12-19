module github.com/paulxiep/caravan/conformance

go 1.26

require (
	github.com/paulxiep/caravan v0.0.0
	github.com/paulxiep/caravan/conformance/wire v0.0.0
	github.com/paulxiep/caravan/rpc/go v0.0.0
)

require golang.org/x/text v0.25.0 // indirect

replace (
	github.com/paulxiep/caravan => ../
	github.com/paulxiep/caravan/conformance/wire => ./wire
	github.com/paulxiep/caravan/rpc/go => ../rpc/go
)

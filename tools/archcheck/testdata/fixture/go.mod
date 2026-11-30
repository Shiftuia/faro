module github.com/Shiftuia/faro

go 1.27.4

require (
	example.com/bridge v0.0.0
	github.com/Shiftuia/hostres v0.0.0
)

replace example.com/bridge => ./bridge
replace github.com/Shiftuia/hostres => ./wire

module github.com/morzecrew/platform-images/images/geoip/src

go 1.27

require (
	github.com/morzecrew/platform-images/shared/go v0.0.0
	github.com/oschwald/maxminddb-golang/v2 v2.10.0
)

require golang.org/x/sys v0.51.0 // indirect

// The shared module reaches the image build through the bake's named context
// `shared`, which the Dockerfile copies to the same relative place.
replace github.com/morzecrew/platform-images/shared/go => ../../../shared/go

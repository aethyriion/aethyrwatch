package web_test

import (
	"crypto/tls"
	"net/http"
)

// insecure takes the certificate that httptest makes.
var insecure = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}

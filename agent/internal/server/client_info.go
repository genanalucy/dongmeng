package server

import (
	"regexp"
	"strings"
)

var (
	appVersionPattern = regexp.MustCompile(`^(?:LiveTrans|Verba)/([A-Za-z0-9][A-Za-z0-9.+_-]{0,31})(?: |$)`)
	clientOSPattern   = regexp.MustCompile(`(iOS|Darwin|Android)[ /](\d{1,3}(?:\.\d{1,3})?)`)
)

// clientInfo says which app sent a request, for the log: the kind of app, its
// version and its system, each "" when the User-Agent does not tell. Only these
// parts are taken: the rest may name the phone, and anybody can write anything
// there. The apps should send "LiveTrans/<version> (iOS 26.1)" or
// "LiveTrans/<version> (Android 15)".
//
// The same function is in cloud-api/internal/http.
func clientInfo(userAgent string) (kind, version, system string) {
	if match := appVersionPattern.FindStringSubmatch(userAgent); match != nil {
		version = match[1]
	}
	if match := clientOSPattern.FindStringSubmatch(userAgent); match != nil {
		system = match[1] + " " + match[2]
	}
	switch {
	case userAgent == "":
	case strings.HasPrefix(userAgent, "Mozilla/"):
		kind = "web"
	case strings.HasPrefix(system, "Android") || strings.HasPrefix(userAgent, "okhttp/"):
		kind = "android"
	case system != "" && version != "":
		kind = "ios"
	default:
		kind = "other"
	}
	return kind, version, system
}

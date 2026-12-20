package youtube

// ClientProfile describes one InnerTube client identity used for player requests.
type ClientProfile struct {
	Name          string
	ClientName    string
	ClientVersion string
	UserAgent     string
	AndroidSDK    int
	DeviceModel   string
}

// DefaultClients returns the supported InnerTube client profiles keyed by short name.
func DefaultClients() map[string]ClientProfile {
	return map[string]ClientProfile{
		"web": {
			Name:          "web",
			ClientName:    "WEB",
			ClientVersion: "2.20261201.01.00",
			UserAgent:     "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		},
		"android": {
			Name:          "android",
			ClientName:    "ANDROID",
			ClientVersion: "20.10.38",
			UserAgent:     "com.google.android.youtube/20.10.38 (Linux; U; Android 14) gzip",
			AndroidSDK:    34,
		},
		"ios": {
			Name:          "ios",
			ClientName:    "IOS",
			ClientVersion: "20.10.4",
			UserAgent:     "com.google.ios.youtube/20.10.4 (iPhone16,2; U; CPU iOS 18_3_2 like Mac OS X;)",
			DeviceModel:   "iPhone16,2",
		},
		"tv_embedded": {
			Name:          "tv_embedded",
			ClientName:    "TVHTML5_SIMPLY_EMBEDDED_PLAYER",
			ClientVersion: "2.0",
			UserAgent:     "Mozilla/5.0 (SMART-TV; LINUX; Tizen 6.0) AppleWebKit/538.1 (KHTML, like Gecko) Version/6.0 TV Safari/538.1",
		},
	}
}

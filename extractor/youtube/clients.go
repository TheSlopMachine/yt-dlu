package youtube

// ClientProfile describes one InnerTube client identity used for player requests.
type ClientProfile struct {
	Name          string
	ClientName    string
	ClientVersion string
	UserAgent     string
	AndroidSDK    int
	DeviceMake    string
	DeviceModel   string
	OSName        string
	OSVersion     string
	ConfigURL     string
	RequiresJS    bool
}

// DefaultClients returns the supported InnerTube client profiles keyed by short name.
func DefaultClients() map[string]ClientProfile {
	return map[string]ClientProfile{
		"web": {
			Name:          "web",
			ClientName:    "WEB",
			ClientVersion: "2.20261201.01.00",
			UserAgent:     "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
			RequiresJS:    true,
		},
		"tv_samsung": {
			Name:          "tv_samsung",
			ClientName:    "TVHTML5",
			ClientVersion: "5.20260707",
			UserAgent:     "Mozilla/5.0 (SMART-TV; Linux; Tizen 2.4.0) AppleWebKit/538.1 (KHTML, like Gecko) Version/2.4.0 TV Safari/538.1",
			DeviceMake:    "Samsung",
			DeviceModel:   "UKS9800",
			OSName:        "Tizen",
			OSVersion:     "2.4.0",
			ConfigURL:     "https://www.youtube.com/tv",
			RequiresJS:    true,
		},
		"visionos": {
			Name:          "visionos",
			ClientName:    "VISIONOS",
			ClientVersion: "1.02",
			UserAgent:     "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
			DeviceMake:    "Apple",
			DeviceModel:   "RealityDevice17,1",
			OSName:        "visionOS",
			OSVersion:     "26.5.23O471",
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
			RequiresJS:    true,
		},
	}
}

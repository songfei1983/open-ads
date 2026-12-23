package decision

// MatchesVideo reports whether a progressive MP4 creative fits this opportunity.
func MatchesVideo(req *VideoRequest, width, height, duration int, mime string) bool {
	if req == nil || width <= 0 || height <= 0 || duration <= 0 || mime != "video/mp4" {
		return false
	}
	if req.Width != width || req.Height != height || req.MinSeconds <= 0 || req.MaxSeconds < req.MinSeconds ||
		duration < req.MinSeconds || duration > req.MaxSeconds {
		return false
	}
	hasMIME, hasProtocol := false, false
	for _, m := range req.MIMEs {
		if m == mime {
			hasMIME = true
		}
	}
	for _, p := range req.Protocols {
		if p == 13 {
			hasProtocol = true
		}
	}
	return hasMIME && hasProtocol
}

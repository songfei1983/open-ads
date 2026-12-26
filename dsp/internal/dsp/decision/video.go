package decision

import "slices"

// MatchesVideo reports whether a progressive MP4 creative fits this opportunity.
func MatchesVideo(req *VideoRequest, width, height, duration int, mime string) bool {
	if req == nil || width <= 0 || height <= 0 || duration <= 0 || mime != "video/mp4" {
		return false
	}
	if req.Width != width || req.Height != height || req.MinSeconds <= 0 || req.MaxSeconds < req.MinSeconds ||
		duration < req.MinSeconds || duration > req.MaxSeconds {
		return false
	}
	return slices.Contains(req.MIMEs, mime) && slices.Contains(req.Protocols, 13)
}

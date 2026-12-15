package securehttp

// BidDeadlineHeader carries the SSP's per-bidder deadline in Unix milliseconds.
// Receivers may shorten their own bid deadline but must never extend it.
const BidDeadlineHeader = "X-OpenAds-Bid-Deadline-Ms"

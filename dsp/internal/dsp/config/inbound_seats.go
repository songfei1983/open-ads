package config

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
)

// InboundSeat is one credential accepted by this DSP's /openrtb2/bid
// endpoint. APIKey is the shared HMAC-SHA256 secret used by the OpenAds v1
// request signature. AllowedCIDRs is optional; an empty list accepts any
// source address for the seat.
type InboundSeat struct {
	SeatID       string       `json:"seat_id"`
	APIKey       string       `json:"api_key"`
	AllowedCIDRs []string     `json:"allowed_cidrs,omitempty"`
	AllowedNets  []*net.IPNet `json:"-"`
}

func parseInboundSeats(raw string) ([]InboundSeat, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var input []InboundSeat
	if err := decoder.Decode(&input); err != nil {
		return nil, fmt.Errorf("invalid DSP_INBOUND_SEATS: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("invalid DSP_INBOUND_SEATS: trailing JSON content")
	}
	if len(input) == 0 {
		return nil, fmt.Errorf("DSP_INBOUND_SEATS must contain at least one seat when set")
	}
	seen := make(map[string]bool, len(input))
	seenKeys := make(map[string]string, len(input))
	seats := make([]InboundSeat, 0, len(input))
	for index, candidate := range input {
		seatID := strings.TrimSpace(candidate.SeatID)
		label := fmt.Sprintf("DSP_INBOUND_SEATS[%d]", index)
		if !validSeatID(seatID) {
			return nil, fmt.Errorf("%s seat_id must be 1-64 characters of letters, digits, '.', '_' or '-'", label)
		}
		if seen[seatID] {
			return nil, fmt.Errorf("%s duplicates seat_id %q", label, seatID)
		}
		seen[seatID] = true
		secret := candidate.APIKey
		if err := validateSeatSecret(label, seatID, secret, seenKeys); err != nil {
			return nil, err
		}
		cidrs, nets, err := parseSeatNetworks(label, seatID, candidate.AllowedCIDRs)
		if err != nil {
			return nil, err
		}
		seats = append(seats, InboundSeat{
			SeatID:       seatID,
			APIKey:       secret,
			AllowedCIDRs: cidrs,
			AllowedNets:  nets,
		})
	}
	return seats, nil
}

func validSeatID(value string) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for _, character := range value {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '.' || character == '_' || character == '-' {
			continue
		}
		return false
	}
	return true
}

func validateSeatSecret(label, seatID, secret string, seenKeys map[string]string) error {
	if len(secret) < 32 || len(secret) > 256 {
		return fmt.Errorf("%s api_key for seat %q must be 32-256 characters", label, seatID)
	}
	if strings.TrimSpace(secret) != secret {
		return fmt.Errorf("%s api_key for seat %q must not have leading or trailing whitespace", label, seatID)
	}
	for _, character := range secret {
		if character <= 0x20 || character == 0x7f {
			return fmt.Errorf("%s api_key for seat %q must not contain whitespace or control characters", label, seatID)
		}
	}
	if previous, exists := seenKeys[secret]; exists {
		return fmt.Errorf("%s api_key is also used by seat %q; seats must use distinct credentials", label, previous)
	}
	seenKeys[secret] = seatID
	return nil
}

func parseSeatNetworks(label, seatID string, allowed []string) ([]string, []*net.IPNet, error) {
	cidrs := make([]string, 0, len(allowed))
	nets := make([]*net.IPNet, 0, len(allowed))
	seenCIDR := make(map[string]bool, len(allowed))
	for _, rawCIDR := range allowed {
		cidr := strings.TrimSpace(rawCIDR)
		if cidr == "" {
			return nil, nil, fmt.Errorf("%s allowed_cidrs for seat %q contains an empty entry", label, seatID)
		}
		if !strings.Contains(cidr, "/") {
			ip := net.ParseIP(cidr)
			if ip == nil {
				return nil, nil, fmt.Errorf("%s allowed_cidrs for seat %q has invalid address %q", label, seatID, rawCIDR)
			}
			if ip.To4() != nil {
				cidr += "/32"
			} else {
				cidr += "/128"
			}
		}
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, nil, fmt.Errorf("%s allowed_cidrs for seat %q has invalid CIDR %q", label, seatID, rawCIDR)
		}
		canonical := network.String()
		if seenCIDR[canonical] {
			continue
		}
		seenCIDR[canonical] = true
		cidrs = append(cidrs, canonical)
		nets = append(nets, network)
	}
	return cidrs, nets, nil
}

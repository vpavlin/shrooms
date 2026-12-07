package rln

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

// Client is the daemon's side: it asks the helper at Addr and always comes back
// with a reply the library can take, never an error, because the library
// waits for one per request.
type Client struct {
	Addr string
	t    tracker
	// Timeout bounds one question. A proof takes about half a second through
	// logosctl; the rest is slack for a busy host.
	Timeout time.Duration
}

// NewClient is a client for the helper at addr (host:port).
func NewClient(addr string) *Client {
	return &Client{Addr: addr, Timeout: 30 * time.Second}
}

func (c *Client) MembershipState() string {
	return c.ask(Request{Op: OpMembershipState})
}

func (c *Client) EpochQuota(ts uint64) string {
	return c.ask(Request{Op: OpEpochQuota, Timestamp: ts})
}

func (c *Client) GenerateProof(signalHex string, ts uint64) string {
	return c.ask(Request{Op: OpGenerateProof, Signal: signalHex, Timestamp: ts})
}

func (c *Client) ValidateProof(signalHex string, ts uint64, proofJSON string) string {
	return c.ask(Request{Op: OpValidateProof, Signal: signalHex, Timestamp: ts, Proof: proofJSON})
}

// ask sends one request on a connection of its own: the helper is on
// loopback, so a connection costs nothing next to the logosctl call behind it,
// and none is left half-read when a request times out.
//
// A helper that cannot be reached, or that fails, is transient: the library
// retries, and meanwhile publishes without a proof, which logos.test accepts.
func (c *Client) ask(req Request) string {
	reply := c.answer(req)
	c.t.observe(req.Op, reply, time.Now())
	return reply
}

func (c *Client) answer(req Request) string {
	resp, err := c.roundTrip(req)
	if err != nil {
		return failure(req.Op, classTransient, "rln_helper_transport", err.Error())
	}
	if resp.Error != "" {
		return failure(req.Op, classTransient, "rln_helper", resp.Error)
	}
	return resp.Result
}

// Stats is what the replies so far say about this daemon's RLN.
func (c *Client) Stats() Stats { return c.t.snapshot() }

func (c *Client) roundTrip(req Request) (Response, error) {
	var resp Response
	conn, err := net.DialTimeout("tcp", c.Addr, c.Timeout)
	if err != nil {
		return resp, fmt.Errorf("rln helper %s: %w", c.Addr, err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(c.Timeout)); err != nil {
		return resp, err
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return resp, fmt.Errorf("rln helper %s: %w", c.Addr, err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return resp, fmt.Errorf("rln helper %s: %w", c.Addr, err)
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return resp, fmt.Errorf("rln helper %s: %w", c.Addr, err)
	}
	return resp, nil
}

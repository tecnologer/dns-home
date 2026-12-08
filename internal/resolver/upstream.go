package resolver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/miekg/dns"
)

// ednsSize is the UDP payload size dns-home advertises, both to upstreams and to clients
// (DNS Flag Day 2020).
const ednsSize = 1232

var errMismatch = errors.New("reply does not match the query")

// exchange asks upstream the client's question with a query of dns-home's own: a fresh
// random ID and its own OPT, keeping only RD, CD and DO from the client. A truncated
// UDP reply is retried over TCP. A reply that doesn't answer the query is an error.
func (srv *Server) exchange(ctx context.Context, req *dns.Msg, upstream string) (*dns.Msg, error) {
	query := upstreamQuery(req)

	resp, _, err := srv.udp.ExchangeContext(ctx, query, upstream)
	if err == nil && resp.Truncated {
		resp, _, err = srv.tcp.ExchangeContext(ctx, query, upstream)
	}

	if err != nil {
		return nil, fmt.Errorf("asking %s: %w", upstream, err)
	}

	err = checkReply(query, resp)
	if err != nil {
		return nil, fmt.Errorf("asking %s: %w", upstream, err)
	}

	return resp, nil
}

func upstreamQuery(req *dns.Msg) *dns.Msg {
	question := req.Question[0]

	query := new(dns.Msg)
	query.SetQuestion(question.Name, question.Qtype) // a fresh ID from crypto/rand
	query.Question[0].Qclass = question.Qclass
	query.Opcode = req.Opcode
	query.RecursionDesired = req.RecursionDesired
	query.CheckingDisabled = req.CheckingDisabled
	query.SetEdns0(ednsSize, clientDO(req))

	return query
}

// checkReply rejects a reply that isn't a response to query's opcode and exact question.
// miekg/dns already checks the ID.
func checkReply(query, resp *dns.Msg) error {
	if !resp.Response || resp.Opcode != query.Opcode || len(resp.Question) != 1 {
		return errMismatch
	}

	asked, got := query.Question[0], resp.Question[0]
	if !strings.EqualFold(asked.Name, got.Name) || asked.Qtype != got.Qtype || asked.Qclass != got.Qclass {
		return errMismatch
	}

	return nil
}

// toClient makes resp an answer to req: the client's ID and question, and only
// dns-home's own OPT, present only if the client sent one.
func toClient(req, resp *dns.Msg) *dns.Msg {
	resp.Id = req.Id
	resp.Question = req.Question
	resp.Extra = slices.DeleteFunc(resp.Extra, func(record dns.RR) bool { return record.Header().Rrtype == dns.TypeOPT })

	if req.IsEdns0() != nil {
		resp.SetEdns0(ednsSize, clientDO(req))
	}

	return resp
}

func clientDO(req *dns.Msg) bool {
	opt := req.IsEdns0()

	return opt != nil && opt.Do()
}

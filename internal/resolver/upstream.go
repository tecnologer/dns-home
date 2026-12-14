package resolver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/tecnologer/dns-home/internal/i18n"
)

// ednsSize is the UDP payload size dns-home advertises, both to upstreams and to clients
// (DNS Flag Day 2020).
const ednsSize = 1232

// hedgeDelay is how long an upstream has before the next one is asked as well.
const hedgeDelay = 100 * time.Millisecond

const (
	errMismatch    = i18n.MessageError("reply does not match the query")
	errNoUpstreams = i18n.MessageError("no upstreams configured")
)

type attempt struct {
	index int // into the upstream list
	resp  *dns.Msg
	err   error
	took  time.Duration
}

// race asks upstreams in order, also asking the next one when the last is slower than
// hedgeDelay or fails. The first NOERROR or NXDOMAIN wins and the other attempts are
// cancelled. With no winner it returns the first reply, or every error.
func (srv *Server) race(ctx context.Context, req *dns.Msg, upstreams []string) (*dns.Msg, error) {
	if len(upstreams) == 0 {
		return nil, errNoUpstreams
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan attempt, len(upstreams)) // buffered: a cancelled attempt never blocks
	launch := func(index int) {
		go func() {
			start := time.Now()
			resp, err := srv.exchange(ctx, req, upstreams[index])

			results <- attempt{index: index, resp: resp, err: err, took: time.Since(start)}
		}()
	}

	timer := time.NewTimer(hedgeDelay)
	defer timer.Stop()

	launch(0)

	next, pending := 1, 1
	defer func() { srv.stats.lookup(next > 1) }()

	var lost []attempt

	for pending > 0 {
		select {
		case <-timer.C:
		case result := <-results:
			pending--

			srv.record(upstreams[result.index], result)

			if result.err == nil && wins(result.resp) {
				srv.outrun(upstreams[:result.index], lost)

				return result.resp, nil
			}

			lost = append(lost, result)
		}

		if next < len(upstreams) {
			launch(next)
			next++
			pending++

			timer.Reset(hedgeDelay)
		}
	}

	return firstReply(lost)
}

func (srv *Server) record(upstream string, result attempt) {
	if result.err != nil {
		srv.stats.failed(upstream)

		return
	}

	srv.stats.answered(upstream, result.took)
}

// outrun counts as failed every upstream in earlier that hadn't replied when a later one won:
// its attempt is cancelled, and it was slower than an upstream asked after it.
func (srv *Server) outrun(earlier []string, replied []attempt) {
	for index, upstream := range earlier {
		if !slices.ContainsFunc(replied, func(result attempt) bool { return result.index == index }) {
			srv.stats.failed(upstream)
		}
	}
}

func wins(resp *dns.Msg) bool {
	return resp.Rcode == dns.RcodeSuccess || resp.Rcode == dns.RcodeNameError
}

// firstReply returns the first reply among attempts that didn't win, or all their errors.
func firstReply(lost []attempt) (*dns.Msg, error) {
	var errs []error

	for _, result := range lost {
		if result.err == nil {
			return result.resp, nil
		}

		errs = append(errs, result.err)
	}

	return nil, errors.Join(errs...)
}

// exchange asks upstream the client's question with a query of dns-home's own: a fresh
// random ID and its own OPT, keeping only RD, CD and DO from the client. A truncated
// UDP reply is retried over TCP. A reply that doesn't answer the query is an error.
func (srv *Server) exchange(ctx context.Context, req *dns.Msg, upstream string) (*dns.Msg, error) {
	query := upstreamQuery(req)

	resp, err := ask(ctx, srv.udp, query, upstream)
	if err == nil && resp.Truncated {
		resp, err = ask(ctx, srv.tcp, query, upstream)
	}

	if err != nil {
		return nil, fmt.Errorf(i18n.T("asking %s: %w"), upstream, err)
	}

	err = checkReply(query, resp)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("asking %s: %w"), upstream, err)
	}

	return resp, nil
}

// ask sends query on a new connection, which also gives each UDP query a random source
// port. miekg/dns honours a context's deadline but not its cancellation, so cancelling
// ctx closes the connection.
func ask(ctx context.Context, client *dns.Client, query *dns.Msg, upstream string) (*dns.Msg, error) {
	conn, err := client.DialContext(ctx, upstream)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("dialing: %w"), err)
	}

	defer func() { _ = conn.Close() }()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	resp, _, err := client.ExchangeWithConnContext(ctx, query, conn)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("exchanging: %w"), err)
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
	resp.Extra = slices.DeleteFunc(resp.Extra, isOPT)

	if req.IsEdns0() != nil {
		resp.SetEdns0(ednsSize, clientDO(req))
	}

	return resp
}

func isOPT(record dns.RR) bool {
	return record.Header().Rrtype == dns.TypeOPT
}

func clientDO(req *dns.Msg) bool {
	opt := req.IsEdns0()

	return opt != nil && opt.Do()
}

// X2: Decision as a side-effect-free function over a frozen, JSON-serialised Decision Basis.
// Checks: (1) one decide() serves live / shadow / three-way replay; (2) what a stored basis can and
// cannot answer when rules-first skipped the model; (3) what happens when a candidate rule uses a
// field that old bases never captured.
package main

import (
	"encoding/json"
	"errors"
	"fmt"

	"cel.dev/cel-go/cel"
)

type Basis struct {
	ID     string         `json:"id"`
	Schema int            `json:"schema"`
	Fields map[string]any `json:"fields"` // allowlisted rule inputs, frozen at decision time
}

type Rule struct{ ID, Expr, System string }

type Proposal struct {
	System string
	By     string // rule:<id> | ai | none
	Calls  int
	Err    string
}

// Provider is the only non-deterministic input. ErrNoRecord = no stored output for this basis.
type Provider func(b Basis) (string, error)

var ErrNoRecord = errors.New("no stored AI output for this basis")

func decide(b Basis, rules []Rule, p Provider) Proposal {
	env, _ := cel.NewEnv(cel.Variable("f", cel.MapType(cel.StringType, cel.DynType)))
	for _, r := range rules {
		ast, iss := env.Compile(r.Expr)
		if iss != nil && iss.Err() != nil {
			return Proposal{Err: "compile " + r.ID + ": " + iss.Err().Error()}
		}
		prg, _ := env.Program(ast, cel.CostLimit(1000))
		out, _, err := prg.Eval(map[string]any{"f": b.Fields})
		if err != nil {
			return Proposal{By: "rule:" + r.ID, Err: "eval: " + err.Error()}
		}
		if out.Value() == true {
			return Proposal{System: r.System, By: "rule:" + r.ID}
		}
	}
	if p == nil {
		return Proposal{By: "none"}
	}
	s, err := p(b)
	if err != nil {
		return Proposal{By: "ai", Err: err.Error()}
	}
	return Proposal{System: s, By: "ai", Calls: 1}
}

func main() {
	// Bases as they would have been frozen and stored (round-tripped through JSON = "from the DB").
	raw := `[
	 {"id":"b1","schema":1,"fields":{"subject":"[ERP] invoice export fails","from_dl":true}},
	 {"id":"b2","schema":1,"fields":{"subject":"[ERP] month-end job stuck","from_dl":true}},
	 {"id":"b3","schema":1,"fields":{"subject":"login problem on portal","from_dl":true}},
	 {"id":"b4","schema":1,"fields":{"subject":"[CRM] duplicate customers","from_dl":true}},
	 {"id":"b5","schema":2,"fields":{"subject":"portal timeout","from_dl":true,"sender_domain":"svc.example"}}
	]`
	var bases []Basis
	if err := json.Unmarshal([]byte(raw), &bases); err != nil {
		panic(err)
	}
	active := []Rule{{"r-erp", `f.subject.startsWith("[ERP]")`, "ERP"}}
	candidate := []Rule{{"r-crm", `f.subject.startsWith("[CRM]")`, "CRM"}} // candidate REPLACES r-erp (e.g. r-erp was judged unsafe)
	candV2 := []Rule{{"r-dom", `f.sender_domain == "svc.example"`, "PORTAL"}}
	candV2guard := []Rule{{"r-dom", `has(f.sender_domain) && f.sender_domain == "svc.example"`, "PORTAL"}}

	// What live rules-first actually stored: AI output only where no active rule answered.
	stored := map[string]string{}
	live := func(b Basis) (string, error) { return "AI:" + b.ID, nil } // stands in for a real Codex call
	fmt.Println("-- live (active ruleset, real provider); store AI output only when it was called --")
	for _, b := range bases {
		p := decide(b, active, live)
		if p.By == "ai" {
			stored[b.ID] = p.System
		}
		fmt.Printf("%s -> %-8s by %-10s calls=%d\n", b.ID, p.System, p.By, p.Calls)
	}
	replay := func(b Basis) (string, error) {
		if s, ok := stored[b.ID]; ok {
			return s, nil
		}
		return "", ErrNoRecord
	}
	arms := []struct {
		name  string
		rules []Rule
	}{{"AI-only", nil}, {"active-hybrid", active}, {"candidate-hybrid(replaces r-erp)", candidate}}
	fmt.Println("-- three-way replay from stored records only (no new Codex calls) --")
	for _, a := range arms {
		ok, missing := 0, 0
		for _, b := range bases {
			p := decide(b, a.rules, replay)
			if p.Err != "" {
				missing++
			} else {
				ok++
			}
		}
		fmt.Printf("%-34s evaluable=%d not-evaluable(no stored AI output)=%d of %d\n", a.name, ok, missing, len(bases))
	}
	fmt.Println("-- candidate rule using a field added in basis schema v2 --")
	for _, set := range []struct {
		n string
		r []Rule
	}{{"unguarded", candV2}, {"has()-guarded", candV2guard}} {
		for _, b := range bases[2:] {
			p := decide(b, set.r, nil)
			fmt.Printf("%-14s %s(schema v%d) -> by=%-10s system=%-7s err=%q\n", set.n, b.ID, b.Schema, p.By, p.System, p.Err)
		}
	}
	// determinism of the rule arm on a stored basis
	a, b := decide(bases[0], active, nil), decide(bases[0], active, nil)
	fmt.Println("-- rule arm deterministic on stored basis:", a == b)
}

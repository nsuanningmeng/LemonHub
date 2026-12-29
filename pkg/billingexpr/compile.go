package billingexpr

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/file"
	"github.com/expr-lang/expr/parser/lexer"
	"github.com/expr-lang/expr/vm"
)

const maxCacheSize = 256

// DefaultExprVersion is used when an expression string has no version prefix.
const DefaultExprVersion = 1

const (
	requestRuleTraceFunction    = "_trace"
	requestRuleTraceIntFunction = "_trace_int"
)

// ParseExprVersion extracts the version tag and body from an expression string.
// Format: "v1:tier(...)" → version=1, body="tier(...)".
// No prefix defaults to DefaultExprVersion.
func ParseExprVersion(exprStr string) (version int, body string) {
	if strings.HasPrefix(exprStr, "v1:") {
		return 1, exprStr[3:]
	}
	return DefaultExprVersion, exprStr
}

// requestRulePatcher adds trace side effects to existing request multipliers
// without changing the stored expression or its numeric result.
type requestRulePatcher struct {
	requestRules         []RequestRuleTrace
	restrictedIdentifier string
}

func (p *requestRulePatcher) Visit(node *ast.Node) {
	if identifier, ok := (*node).(*ast.IdentifierNode); ok {
		switch identifier.Value {
		case requestRuleTraceFunction, requestRuleTraceIntFunction:
			p.restrictedIdentifier = identifier.Value
		}
		return
	}

	conditional, ok := (*node).(*ast.ConditionalNode)
	if !ok || !conditional.Ternary || !usesRequestProbe(conditional.Cond) {
		return
	}
	multiplier, ok := requestRuleNumber(conditional.Exp1)
	fallback, fallbackOK := requestRuleNumber(conditional.Exp2)
	if !ok || !fallbackOK || fallback != 1 {
		return
	}

	ruleIndex := len(p.requestRules)
	p.requestRules = append(p.requestRules, RequestRuleTrace{
		Cond:       conditional.Cond.String(),
		Multiplier: multiplier,
	})

	traceFunction := requestRuleTraceFunction
	var multiplierNode ast.Node = &ast.FloatNode{Value: multiplier}
	if _, multiplierIsInt := conditional.Exp1.(*ast.IntegerNode); multiplierIsInt {
		if _, fallbackIsInt := conditional.Exp2.(*ast.IntegerNode); fallbackIsInt {
			traceFunction = requestRuleTraceIntFunction
			multiplierNode = conditional.Exp1
		}
	}

	ast.Patch(node, &ast.CallNode{
		Callee: &ast.IdentifierNode{Value: traceFunction},
		Arguments: []ast.Node{
			&ast.IntegerNode{Value: ruleIndex},
			conditional.Cond,
			multiplierNode,
		},
	})
}

func requestRuleNumber(node ast.Node) (float64, bool) {
	switch value := node.(type) {
	case *ast.IntegerNode:
		return float64(value.Value), true
	case *ast.FloatNode:
		return value.Value, true
	default:
		return 0, false
	}
}

func usesRequestProbe(node ast.Node) bool {
	return ast.Find(node, func(node ast.Node) bool {
		identifier, ok := node.(*ast.IdentifierNode)
		if !ok {
			return false
		}
		switch identifier.Value {
		case "param", "header", "hour", "minute", "weekday", "month", "day":
			return true
		default:
			return false
		}
	}) != nil
}

type cachedEntry struct {
	prog         *vm.Program
	usedVars     map[string]bool
	bodyRequired bool
	requestRules []RequestRuleTrace
	version      int
}

var (
	cacheMu sync.RWMutex
	cache   = make(map[string]*cachedEntry, 64)
)

// compileEnvPrototypeV1 is the v1 type-checking prototype used at compile time.
var compileEnvPrototypeV1 = map[string]interface{}{
	"p":          float64(0),
	"c":          float64(0),
	"len":        float64(0),
	"cr":         float64(0),
	"cc":         float64(0),
	"cc1h":       float64(0),
	"cc12h":      float64(0),
	"img":        float64(0),
	"img_o":      float64(0),
	"ai":         float64(0),
	"ao":         float64(0),
	"tier":       func(string, float64) float64 { return 0 },
	"_trace":     func(int, bool, float64) float64 { return 1 },
	"_trace_int": func(int, bool, int) int { return 1 },
	"header":     func(string) string { return "" },
	"param":      func(string) interface{} { return nil },
	"has":        func(interface{}, string) bool { return false },
	"hour":       func(string) int { return 0 },
	"minute":     func(string) int { return 0 },
	"weekday":    func(string) int { return 0 },
	"month":      func(string) int { return 0 },
	"day":        func(string) int { return 0 },
	"max":        math.Max,
	"min":        math.Min,
	"abs":        math.Abs,
	"ceil":       math.Ceil,
	"floor":      math.Floor,
}

func getCompileEnv(version int) map[string]interface{} {
	switch version {
	default:
		return compileEnvPrototypeV1
	}
}

// CompileFromCache compiles an expression string, using a cached program when
// available. The cache is keyed by the SHA-256 hex digest of the expression.
func CompileFromCache(exprStr string) (*vm.Program, error) {
	return compileFromCacheByHash(exprStr, ExprHashString(exprStr))
}

// CompileFromCacheByHash is like CompileFromCache but accepts a pre-computed
// hash, useful when the caller already has the BillingSnapshot.ExprHash.
func CompileFromCacheByHash(exprStr, hash string) (*vm.Program, error) {
	return compileFromCacheByHash(exprStr, hash)
}

func compileFromCacheByHash(exprStr, hash string) (*vm.Program, error) {
	entry, err := compileEntryFromCacheByHash(exprStr, hash)
	if err != nil {
		return nil, err
	}
	return entry.prog, nil
}

// The expression compiler's AST node limit does not bound recursion before
// the first node is created. Count syntax with its lexer so quoted tier names,
// request parameters and comments never affect the nesting budget.
func checkExpressionSize(body string) error {
	const maxBytes, maxDepth, maxTokens = 64 << 10, 256, 16384
	if len(body) > maxBytes {
		return fmt.Errorf("billing expression exceeds %d bytes", maxBytes)
	}
	if len(body) <= maxDepth {
		return nil
	}
	scanner := lexer.New()
	scanner.Reset(file.NewSource(body))
	depth := 0
	for count := 0; ; count++ {
		token, err := scanner.Next()
		if err != nil {
			return fmt.Errorf("expr compile error: %w", err)
		}
		if token.Kind == lexer.EOF {
			return nil
		}
		if count >= maxTokens {
			return fmt.Errorf("billing expression exceeds %d tokens", maxTokens)
		}
		if token.Is(lexer.Bracket, "(", "[", "{") {
			depth++
			if depth > maxDepth {
				return fmt.Errorf("billing expression nesting exceeds %d levels", maxDepth)
			}
		} else if token.Is(lexer.Bracket, ")", "]", "}") {
			depth--
		}
	}
}

func compileEntryFromCacheByHash(exprStr, hash string) (*cachedEntry, error) {
	cacheMu.RLock()
	if entry, ok := cache[hash]; ok {
		cacheMu.RUnlock()
		return entry, nil
	}
	cacheMu.RUnlock()

	version, body := ParseExprVersion(exprStr)
	if err := checkExpressionSize(body); err != nil {
		return nil, err
	}
	patcher := &requestRulePatcher{}
	prog, err := expr.Compile(body, expr.Env(getCompileEnv(version)), expr.Patch(patcher), expr.AsFloat64())
	if patcher.restrictedIdentifier != "" {
		return nil, fmt.Errorf("expr compile error: identifier %q is reserved for internal use", patcher.restrictedIdentifier)
	}
	if err != nil {
		return nil, fmt.Errorf("expr compile error: %w", err)
	}

	entry := &cachedEntry{
		prog:         prog,
		usedVars:     extractUsedVars(prog),
		bodyRequired: requestBodyRequired(prog),
		requestRules: patcher.requestRules,
		version:      version,
	}
	cacheMu.Lock()
	if len(cache) >= maxCacheSize {
		cache = make(map[string]*cachedEntry, 64)
	}
	cache[hash] = entry
	cacheMu.Unlock()

	return entry, nil
}

// ExprVersion returns the version of a cached expression. Returns DefaultExprVersion
// if the expression hasn't been compiled yet or is empty.
func ExprVersion(exprStr string) int {
	if exprStr == "" {
		return DefaultExprVersion
	}
	hash := ExprHashString(exprStr)
	cacheMu.RLock()
	if entry, ok := cache[hash]; ok {
		cacheMu.RUnlock()
		return entry.version
	}
	cacheMu.RUnlock()
	v, _ := ParseExprVersion(exprStr)
	return v
}

func extractUsedVars(prog *vm.Program) map[string]bool {
	vars := make(map[string]bool)
	node := prog.Node()
	ast.Find(node, func(n ast.Node) bool {
		if id, ok := n.(*ast.IdentifierNode); ok {
			switch id.Value {
			case requestRuleTraceFunction, requestRuleTraceIntFunction:
				return false
			}
			vars[id.Value] = true
		}
		return false
	})
	return vars
}

// requestBodyRequired also accounts for calls through the expression environment,
// such as let f = $env[header("selector")]; f("service_tier"). Known non-param
// members do not need a body; an escaping environment or dynamic member may.
func requestBodyRequired(prog *vm.Program) bool {
	safeEnvironmentReads := make(map[*ast.IdentifierNode]bool)
	ast.Find(prog.Node(), func(node ast.Node) bool {
		member, ok := node.(*ast.MemberNode)
		if !ok {
			return false
		}
		env, ok := member.Node.(*ast.IdentifierNode)
		if !ok || env.Value != "$env" {
			return false
		}
		if key, ok := member.Property.(*ast.StringNode); ok && key.Value != "param" {
			safeEnvironmentReads[env] = true
		}
		return false
	})
	return ast.Find(prog.Node(), func(node ast.Node) bool {
		id, ok := node.(*ast.IdentifierNode)
		return ok && (id.Value == "param" || (id.Value == "$env" && !safeEnvironmentReads[id]))
	}) != nil
}

// RequestBodyRequired reports whether the compiled program can access param.
// Invalid expressions return their compile error before callers read a body.
// This cached metadata is independent of the externally exposed UsedVars map.
func RequestBodyRequired(exprStr string) (bool, error) {
	entry, err := compileEntryFromCacheByHash(exprStr, ExprHashString(exprStr))
	if err != nil {
		return false, err
	}
	return entry.bodyRequired, nil
}

// UsedVars returns the set of identifier names referenced by an expression.
// The result is cached alongside the compiled program. Returns nil for empty input.
func UsedVars(exprStr string) map[string]bool {
	if exprStr == "" {
		return nil
	}
	hash := ExprHashString(exprStr)
	cacheMu.RLock()
	if entry, ok := cache[hash]; ok {
		cacheMu.RUnlock()
		return entry.usedVars
	}
	cacheMu.RUnlock()

	// Compile (and cache) to populate usedVars
	if _, err := compileFromCacheByHash(exprStr, hash); err != nil {
		return nil
	}
	cacheMu.RLock()
	entry, ok := cache[hash]
	cacheMu.RUnlock()
	if ok {
		return entry.usedVars
	}
	return nil
}

// InvalidateCache clears the compiled-expression cache.
// Called when billing rules are updated.
func InvalidateCache() {
	cacheMu.Lock()
	cache = make(map[string]*cachedEntry, 64)
	cacheMu.Unlock()
}

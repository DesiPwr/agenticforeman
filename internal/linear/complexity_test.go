package linear

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// linearMaxComplexity is the most Linear accepts for one query. A query
// above it is refused with HTTP 400 "Query too complex" before it runs.
const linearMaxComplexity = 10000

// linearDefaultPage is the page size Linear charges for a connection that
// names no first or last.
const linearDefaultPage = 50

var firstArg = regexp.MustCompile(`\b(first|last):\s*(\d+)`)

// queryCost estimates a query's complexity the way Linear charges lists: a
// connection (a field whose selection opens with nodes) costs its page size,
// and connections nested in one another multiply. It returns the largest
// product along any path and the connections that name no page size.
func queryCost(q string) (worst int, unbounded []string) {
	stack := []int{1}
	worst = 1
	for i := 0; i < len(q); {
		switch {
		case q[i] == '}':
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			i++
		case isNameStart(q[i]):
			f := readField(q, i)
			i = f.next
			if !f.opens {
				continue
			}
			mult, bounded := chargedPage(f.args, opensWithNodes(q, f.next))
			if !bounded {
				unbounded = append(unbounded, f.name)
			}
			product := stack[len(stack)-1] * mult
			worst = max(worst, product)
			stack = append(stack, product)
		default:
			i++
		}
	}
	return worst, unbounded
}

// field is one name in a query, its arguments, whether a selection set
// opens after it, and where scanning goes on.
type field struct {
	name, args string
	opens      bool
	next       int
}

func readField(q string, i int) field {
	j := i
	for j < len(q) && isNamePart(q[j]) {
		j++
	}
	f := field{name: q[i:j]}
	k := skipSpace(q, j)
	if k < len(q) && q[k] == '(' {
		end := matching(q, k)
		f.args, k = q[k+1:end], skipSpace(q, end+1)
	}
	if k < len(q) && q[k] == '{' {
		f.opens, k = true, k+1
	}
	f.next = k
	return f
}

// chargedPage is what Linear charges for a field: 1 for an object, the first
// or last argument for a connection, or the default page when it names none.
func chargedPage(args string, connection bool) (size int, bounded bool) {
	if !connection {
		return 1, true
	}
	m := firstArg.FindStringSubmatch(args)
	if m == nil {
		return linearDefaultPage, false
	}
	n, _ := strconv.Atoi(m[2])
	return n, true
}

func isNameStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isNamePart(c byte) bool { return isNameStart(c) || c >= '0' && c <= '9' }

func skipSpace(s string, i int) int {
	for i < len(s) && strings.ContainsRune(" \t\r\n", rune(s[i])) {
		i++
	}
	return i
}

// matching returns the index of the parenthesis closing the one at open.
func matching(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(s) - 1
}

func opensWithNodes(s string, i int) bool {
	return strings.HasPrefix(s[skipSpace(s, i):], "nodes")
}

func TestQueryCostCountsAnUnboundedListAsFifty(t *testing.T) {
	worst, unbounded := queryCost(`query { teams(filter: {key: {eq: $t}}) { nodes { states(first: 250) { nodes { name } } } } }`)
	if worst != 50*250 {
		t.Errorf("worst = %d, want %d", worst, 50*250)
	}
	if len(unbounded) != 1 || unbounded[0] != "teams" {
		t.Errorf("unbounded = %q, want [teams]", unbounded)
	}
}

func TestQueryCostOfASingleObjectIsOne(t *testing.T) {
	if worst, unbounded := queryCost(`query { issue(id: $id) { id state { name } } }`); worst != 1 || len(unbounded) != 0 {
		t.Errorf("queryCost = %d %q, want 1 []", worst, unbounded)
	}
}

// Every query afm sends must stay under Linear's limit and bound every list:
// an unbounded list is charged as 50 whatever the workspace holds, so a
// query that passes in one workspace's tests can be refused by Linear.
func TestEveryQueryFitsLinearsComplexityLimit(t *testing.T) {
	queries := map[string]string{
		"issueIDQuery": issueIDQuery, "commentQuery": commentQuery, "commentsQuery": commentsQuery,
		"createLookupQuery": createLookupQuery, "descriptionQuery": descriptionQuery, "getQuery": getQuery,
		"pickedQuery": pickedQuery, "pickedBatchQuery": pickedBatchQuery, "linkIDsQuery": linkIDsQuery,
		"relationsQuery": relationsQuery, "findQuestionQuery": findQuestionQuery, "readyQuery": readyQuery,
		"issueStatesQuery": issueStatesQuery, "teamStatesQuery": teamStatesQuery,
	}
	for name, q := range queries {
		t.Run(name, func(t *testing.T) {
			worst, unbounded := queryCost(q)
			if len(unbounded) > 0 {
				t.Errorf("lists with no first or last, charged as %d each: %q", linearDefaultPage, unbounded)
			}
			if worst > linearMaxComplexity {
				t.Errorf("nested lists cost %d, over Linear's %d", worst, linearMaxComplexity)
			}
		})
	}
}

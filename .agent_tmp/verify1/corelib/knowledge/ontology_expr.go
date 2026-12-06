package knowledge

import "strings"

// OntologyExpr is a structured aggregate. It is not free SQL.
// Ops are sum, avg, min, max, count, add, sub, mul, and div. Depth is at most 6.
type OntologyExpr struct {
	Op   string         `json:"op"`
	Col  *OntologyCol   `json:"col,omitempty"`
	Args []OntologyExpr `json:"args,omitempty"`
}

// OntologyCol is one leaf column. DatasetID is kb_tables.id and ColumnID is kb_columns.id.
type OntologyCol struct {
	DatasetID string `json:"dataset_id"`
	ColumnID  string `json:"column_id"`
}

const ontologyExprMaxDepth = 6

func ontologyExprDepth(expr OntologyExpr) int {
	depth := 1
	for _, arg := range expr.Args {
		if next := ontologyExprDepth(arg); next+1 > depth {
			depth = next + 1
		}
	}
	return depth
}

func ontologyExprAllowed(expr OntologyExpr) bool {
	return ontologyExprAllowedAt(expr, 1)
}

func ontologyExprAllowedAt(expr OntologyExpr, depth int) bool {
	if depth > ontologyExprMaxDepth || strings.TrimSpace(expr.Op) == "" {
		return false
	}
	switch expr.Op {
	case "sum", "avg", "min", "max", "count":
		return expr.Col != nil && strings.TrimSpace(expr.Col.DatasetID) != "" && strings.TrimSpace(expr.Col.ColumnID) != "" && len(expr.Args) == 0
	case "add", "sub", "mul", "div":
		if expr.Col != nil || len(expr.Args) < 2 {
			return false
		}
		for _, arg := range expr.Args {
			if !ontologyExprAllowedAt(arg, depth+1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

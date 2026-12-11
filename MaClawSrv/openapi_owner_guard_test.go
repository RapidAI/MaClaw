package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Every admin route the document calls owner-only must enforce it in the
// handler. A route that only says so in the document is a route an operator
// session can still change (2026-12-11: the desktop keepalive write and the
// help mirror schedule writes were documented as operator-level long after
// they started changing what runs on a tenant).
//
// The check reads the package source: it maps every registered admin route
// to its handler and asks whether the owner role is enforced from there —
// through the shared requireAdminOwner, through a helper that enforces it,
// or through a hand-written comparison of the admin role. Reachable, not
// "called on every path": a handler may hand the work to a helper.
func TestOpenAPIOwnerOnlyRoutesEnforceTheOwnerRole(t *testing.T) {
	handlers := adminRouteHandlers(t)
	infos := adminPackageFuncs(t)
	for _, route := range openAPIRoutes {
		if routeOpenAPIAdminRole(route) != "owner" {
			continue
		}
		key := route.Method + " " + route.Path
		handler, ok := handlers[key]
		if !ok {
			t.Fatalf("owner-only route is not registered: %s", key)
		}
		if !adminEnforcesTheOwnerRole(handler, infos, map[string]bool{}) {
			t.Fatalf("owner-only route does not enforce the owner role: %s (handler %s)", key, handler)
		}
	}
}

// adminFuncInfo is what one function of the package says about itself: the
// functions it calls, and whether it compares an admin role with "owner".
type adminFuncInfo struct {
	calls      []string
	checksRole bool
}

// adminRouteHandlers maps "METHOD PATH" to the handler the mux registers.
func adminRouteHandlers(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, file := range adminPackageFiles(t) {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "HandleFunc" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			pattern, err := strconv.Unquote(lit.Value)
			if err != nil || !strings.Contains(pattern, "/api/v1/admin/") {
				return true
			}
			for _, name := range adminSelectorNames(call.Args[1]) {
				if strings.HasPrefix(name, "handle") {
					out[pattern] = name
					break
				}
			}
			return true
		})
	}
	return out
}

// adminPackageFuncs reads what every function of the package calls and
// whether it compares an admin role with "owner".
func adminPackageFuncs(t *testing.T) map[string]adminFuncInfo {
	t.Helper()
	out := map[string]adminFuncInfo{}
	for _, file := range adminPackageFiles(t) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			info := adminFuncInfo{}
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				switch typed := node.(type) {
				case *ast.CallExpr:
					switch target := typed.Fun.(type) {
					case *ast.SelectorExpr:
						info.calls = append(info.calls, target.Sel.Name)
					case *ast.Ident:
						info.calls = append(info.calls, target.Name)
					}
				case *ast.BinaryExpr:
					if adminIsOwnerRoleCompare(typed) {
						info.checksRole = true
					}
				}
				return true
			})
			out[fn.Name.Name] = info
		}
	}
	return out
}

// adminEnforcesTheOwnerRole asks whether the owner role is enforced from
// this handler, directly or through a helper.
func adminEnforcesTheOwnerRole(name string, infos map[string]adminFuncInfo, seen map[string]bool) bool {
	if seen[name] {
		return false
	}
	seen[name] = true
	info, ok := infos[name]
	if !ok {
		return false
	}
	if info.checksRole {
		return true
	}
	for _, called := range info.calls {
		if called == "requireAdminOwner" {
			return true
		}
		if _, known := infos[called]; !known {
			continue
		}
		if adminEnforcesTheOwnerRole(called, infos, seen) {
			return true
		}
	}
	return false
}

// adminIsOwnerRoleCompare reports whether the expression compares the role
// of an admin user with "owner".
func adminIsOwnerRoleCompare(expr *ast.BinaryExpr) bool {
	if expr.Op != token.EQL && expr.Op != token.NEQ {
		return false
	}
	isRole := func(e ast.Expr) bool {
		sel, ok := e.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "Role"
	}
	isOwner := func(e ast.Expr) bool {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return false
		}
		value, err := strconv.Unquote(lit.Value)
		return err == nil && value == "owner"
	}
	return (isRole(expr.X) && isOwner(expr.Y)) || (isRole(expr.Y) && isOwner(expr.X))
}

// adminPackageFiles parses the package sources without the test files.
func adminPackageFiles(t *testing.T) []*ast.File {
	t.Helper()
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(info os.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatalf("parse package: %v", err)
	}
	var out []*ast.File
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			out = append(out, file)
		}
	}
	return out
}

// adminSelectorNames lists the method names used in an expression.
func adminSelectorNames(expr ast.Expr) []string {
	var out []string
	ast.Inspect(expr, func(node ast.Node) bool {
		sel, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		out = append(out, sel.Sel.Name)
		return true
	})
	return out
}

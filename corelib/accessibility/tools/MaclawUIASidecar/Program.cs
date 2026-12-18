// Maclaw UIA sidecar — long-lived UI Automation process.
// Protocol: one JSON object per line on stdin; one JSON response per line on stdout.
//
// Build (Framework 4.x):
//   csc /nologo /t:exe /out:maclaw-uia-sidecar.exe ^
//       /r:UIAutomationClient.dll /r:UIAutomationTypes.dll /r:WindowsBase.dll Program.cs
//
// Ops: ping | enum | find | invoke_at | set_value_at | select_at | expand_at | scroll_into_view_at | focus_at

using System;
using System.Collections.Generic;
using System.Globalization;
using System.Runtime.InteropServices;
using System.Text;
using System.Windows.Automation;
// Minimal JSON writer/parser for our fixed shapes (no System.Web.Extensions).

namespace MaclawUIASidecar
{
    class Program
    {
        [DllImport("user32.dll")]
        static extern bool SetProcessDpiAwarenessContext(IntPtr value);

        [STAThread]
        static void Main(string[] args)
        {
            try { SetProcessDpiAwarenessContext(new IntPtr(-4)); } catch { }
            Console.InputEncoding = Encoding.UTF8;
            Console.OutputEncoding = Encoding.UTF8;
            string line;
            while ((line = Console.ReadLine()) != null)
            {
                line = line.Trim();
                if (line.Length == 0) continue;
                try
                {
                    var req = JsonMini.ParseObject(line);
                    string op = JsonMini.GetString(req, "op");
                    if (op == "ping")
                    {
                        WriteOk(new Dictionary<string, object> { { "pong", true } });
                    }
                    else if (op == "enum")
                    {
                        string window = JsonMini.GetString(req, "window");
                        int depth = JsonMini.GetInt(req, "depth", 3);
                        if (depth < 1) depth = 1;
                        if (depth > 8) depth = 8;
                        string hwnd = JsonMini.GetString(req, "hwnd");
                        List<object> els;
                        if (!string.IsNullOrEmpty(hwnd))
                            els = EnumHandle(hwnd, depth);
                        else
                            els = EnumWindows(window, depth);
                        WriteOk(new Dictionary<string, object> { { "elements", els } });
                    }
                    else if (op == "find")
                    {
                        string window = JsonMini.GetString(req, "window");
                        string role = JsonMini.GetString(req, "role");
                        string name = JsonMini.GetString(req, "name");
                        var el = FindEl(window, role, name);
                        WriteOk(new Dictionary<string, object> { { "element", el } });
                    }
                    else if (op == "invoke_at")
                    {
                        int x = JsonMini.GetInt(req, "x", 0);
                        int y = JsonMini.GetInt(req, "y", 0);
                        var r = InvokeAt(x, y);
                        WriteOk(r);
                    }
                    else if (op == "set_value_at")
                    {
                        int x = JsonMini.GetInt(req, "x", 0);
                        int y = JsonMini.GetInt(req, "y", 0);
                        string text = JsonMini.GetString(req, "text");
                        var r = SetValueAt(x, y, text);
                        WriteOk(r);
                    }
                    else if (op == "select_at")
                    {
                        var r = PatternAt(JsonMini.GetInt(req, "x", 0), JsonMini.GetInt(req, "y", 0), "select");
                        WriteOk(r);
                    }
                    else if (op == "expand_at")
                    {
                        var r = PatternAt(JsonMini.GetInt(req, "x", 0), JsonMini.GetInt(req, "y", 0), "expand");
                        WriteOk(r);
                    }
                    else if (op == "scroll_into_view_at")
                    {
                        var r = PatternAt(JsonMini.GetInt(req, "x", 0), JsonMini.GetInt(req, "y", 0), "scroll");
                        WriteOk(r);
                    }
                    else if (op == "focus_at")
                    {
                        var r = PatternAt(JsonMini.GetInt(req, "x", 0), JsonMini.GetInt(req, "y", 0), "focus");
                        WriteOk(r);
                    }
                    else if (op == "password_at")
                    {
                        WriteOk(PasswordAt(JsonMini.GetInt(req, "x", 0), JsonMini.GetInt(req, "y", 0)));
                    }
                    else if (op == "focus_info")
                    {
                        WriteOk(FocusInfo());
                    }
                    else
                    {
                        WriteErr("unknown op: " + op);
                    }
                }
                catch (Exception ex)
                {
                    WriteErr(ex.Message);
                }
            }
        }

        static void WriteOk(Dictionary<string, object> extra)
        {
            var d = new Dictionary<string, object> { { "ok", true } };
            if (extra != null)
            {
                foreach (var kv in extra) d[kv.Key] = kv.Value;
            }
            Console.WriteLine(JsonMini.Serialize(d));
        }

        static void WriteErr(string msg)
        {
            Console.WriteLine(JsonMini.Serialize(new Dictionary<string, object> {
                { "ok", false }, { "error", msg ?? "" }
            }));
        }

        static List<object> EnumHandle(string hwnd, int depth)
        {
            var list = new List<object>();
            // The hex form is the full pointer bits. A signed long rejects
            // any handle above 2^63-1, including a 32-bit HWND sign-extended
            // to 64 bits.
            ulong bits;
            if (!ulong.TryParse(hwnd, NumberStyles.AllowHexSpecifier, CultureInfo.InvariantCulture, out bits) || bits == 0)
                throw new InvalidOperationException("window handle is not a hex string");
            AutomationElement el = null;
            try { el = AutomationElement.FromHandle(new IntPtr(unchecked((long)bits))); }
            catch { }
            if (el == null)
                throw new InvalidOperationException("window handle has no element");
            list.Add(NodeFromElement(el, depth));
            return list;
        }

        static List<object> EnumWindows(string window, int depth)
        {
            var root = AutomationElement.RootElement;
            var list = new List<object>();
            if (string.IsNullOrEmpty(window))
            {
                var wins = root.FindAll(TreeScope.Children, Condition.TrueCondition);
                foreach (AutomationElement w in wins)
                {
                    string name = SafeName(w);
                    if (string.IsNullOrEmpty(name)) continue;
                    list.Add(NodeFromElement(w, 1)); // top-level only
                }
                return list;
            }
            var win = FindWindowBySubstring(window);
            if (win == null) return list;
            list.Add(NodeFromElement(win, depth));
            return list;
        }

        static Dictionary<string, object> FindEl(string window, string role, string name)
        {
            var win = FindWindowBySubstring(window);
            if (win == null) return null;
            Condition cond;
            var nameCond = new PropertyCondition(AutomationElement.NameProperty, name ?? "");
            ControlType ct = MapRole(role);
            if (ct != null)
            {
                var typeCond = new PropertyCondition(AutomationElement.ControlTypeProperty, ct);
                cond = new AndCondition(typeCond, nameCond);
            }
            else
            {
                cond = nameCond;
            }
            var el = win.FindFirst(TreeScope.Descendants, cond);
            if (el == null) return null;
            return NodeFromElement(el, 1);
        }

        static AutomationElement FindWindowBySubstring(string window)
        {
            if (string.IsNullOrEmpty(window)) return null;
            var root = AutomationElement.RootElement;
            var wins = root.FindAll(TreeScope.Children, Condition.TrueCondition);
            AutomationElement best = null;
            int bestScore = 0;
            foreach (AutomationElement w in wins)
            {
                string n = SafeName(w);
                int score = ScoreWindowTitle(window, n);
                if (score > bestScore)
                {
                    bestScore = score;
                    best = w;
                }
            }
            return best;
        }

        // Same ranking as corelib/computeruse.ScoreWindowHint for the cases that
        // do not need the alias table: exact, app suffix, or chat-app prefix.
        // A raw Contains match focused the wrong lookalike window (devtools vs chat).
        static int ScoreWindowTitle(string hint, string title)
        {
            hint = NormTitle(hint);
            title = NormTitle(title);
            if (hint.Length == 0 || title.Length == 0) return 0;
            if (hint == title) return 1000;
            if (hint.Length < 2) return 0;
            string suf = TitleSuffix(title);
            string pre = TitlePrefix(title);
            if (hint == suf) return 920;
            if (pre != title && hint == pre) return 880;
            return 0;
        }

        static string NormTitle(string s)
        {
            if (string.IsNullOrEmpty(s)) return "";
            s = s.Replace("\u200b", "").Replace("\u200c", "").Replace("\u200d", "").Replace("\ufeff", "");
            s = s.Trim().TrimStart('*').Trim().ToLowerInvariant();
            var parts = s.Split(new[] { ' ', '\t', '\r', '\n' }, StringSplitOptions.RemoveEmptyEntries);
            return string.Join(" ", parts);
        }

        static string TitleSuffix(string title)
        {
            int at;
            int sep;
            if (!LastTitleSep(title, out at, out sep)) return title;
            return title.Substring(at + sep).Trim();
        }

        static string TitlePrefix(string title)
        {
            int at;
            int sep;
            if (!FirstTitleSep(title, out at, out sep)) return title;
            return title.Substring(0, at).Trim();
        }

        static readonly string[] TitleSeps = { " - ", " — ", " – ", " | " };

        static bool LastTitleSep(string title, out int at, out int sepLen)
        {
            at = -1;
            sepLen = 0;
            foreach (string sep in TitleSeps)
            {
                int i = title.LastIndexOf(sep, StringComparison.Ordinal);
                if (i > at) { at = i; sepLen = sep.Length; }
            }
            return at >= 0;
        }

        static bool FirstTitleSep(string title, out int at, out int sepLen)
        {
            at = int.MaxValue;
            sepLen = 0;
            bool found = false;
            foreach (string sep in TitleSeps)
            {
                int i = title.IndexOf(sep, StringComparison.Ordinal);
                if (i >= 0 && i < at) { at = i; sepLen = sep.Length; found = true; }
            }
            return found;
        }

        static Dictionary<string, object> NodeFromElement(AutomationElement el, int depth)
        {
            var rect = el.Current.BoundingRectangle;
            string role = "";
            try { role = el.Current.ControlType.ProgrammaticName.Replace("ControlType.", ""); }
            catch { }
            bool password = false;
            bool known = false;
            try { password = el.Current.IsPassword; known = true; }
            catch { }
            // A failed read must not copy the control's value out.
            if (!known)
                password = true;
            string val = "";
            if (!password)
            {
                try
                {
                    object pat;
                    if (el.TryGetCurrentPattern(ValuePattern.Pattern, out pat))
                    {
                        var vp = pat as ValuePattern;
                        if (vp != null) val = vp.Current.Value ?? "";
                    }
                }
                catch { }
            }

            var node = new Dictionary<string, object>
            {
                { "role", role },
                { "name", SafeName(el) },
                { "x", (int)rect.X },
                { "y", (int)rect.Y },
                { "width", (int)rect.Width },
                { "height", (int)rect.Height },
            };
            if (password) node["password"] = true;
            else node["value"] = val;
            string autoId = SafeAutomationId(el);
            if (!string.IsNullOrEmpty(autoId)) node["automation_id"] = autoId;
            var pats = CollectPatterns(el);
            if (pats.Count > 0) node["patterns"] = pats;
            if (depth > 1)
            {
                var kids = new List<object>();
                try
                {
                    var children = el.FindAll(TreeScope.Children, Condition.TrueCondition);
                    foreach (AutomationElement c in children)
                    {
                        kids.Add(NodeFromElement(c, depth - 1));
                    }
                }
                catch { }
                if (kids.Count > 0) node["children"] = kids;
            }
            return node;
        }

        static string SafeName(AutomationElement el)
        {
            try { return el.Current.Name ?? ""; }
            catch { return ""; }
        }

        static string SafeAutomationId(AutomationElement el)
        {
            try { return el.Current.AutomationId ?? ""; }
            catch { return ""; }
        }

        static List<object> CollectPatterns(AutomationElement el)
        {
            var pats = new List<object>();
            object dummy;
            try { if (el.TryGetCurrentPattern(InvokePattern.Pattern, out dummy)) pats.Add("invoke"); } catch { }
            try { if (el.TryGetCurrentPattern(ValuePattern.Pattern, out dummy)) pats.Add("value"); } catch { }
            try { if (el.TryGetCurrentPattern(TogglePattern.Pattern, out dummy)) pats.Add("toggle"); } catch { }
            try { if (el.TryGetCurrentPattern(SelectionItemPattern.Pattern, out dummy)) pats.Add("select"); } catch { }
            try { if (el.TryGetCurrentPattern(ExpandCollapsePattern.Pattern, out dummy)) pats.Add("expand"); } catch { }
            return pats;
        }

        static Dictionary<string, object> InvokeAt(int x, int y)
        {
            AutomationElement el = null;
            try { el = AutomationElement.FromPoint(new System.Windows.Point(x, y)); }
            catch { }
            if (el == null)
                return new Dictionary<string, object> { { "invoked", false }, { "strategy", "none" } };
            object pat;
            try
            {
                if (el.TryGetCurrentPattern(InvokePattern.Pattern, out pat))
                {
                    ((InvokePattern)pat).Invoke();
                    return new Dictionary<string, object> { { "invoked", true }, { "strategy", "invoke" } };
                }
            }
            catch { }
            try
            {
                if (el.TryGetCurrentPattern(TogglePattern.Pattern, out pat))
                {
                    ((TogglePattern)pat).Toggle();
                    return new Dictionary<string, object> { { "invoked", true }, { "strategy", "toggle" } };
                }
            }
            catch { }
            try
            {
                if (el.TryGetCurrentPattern(SelectionItemPattern.Pattern, out pat))
                {
                    ((SelectionItemPattern)pat).Select();
                    return new Dictionary<string, object> { { "invoked", true }, { "strategy", "select" } };
                }
            }
            catch { }
            try
            {
                if (el.TryGetCurrentPattern(ExpandCollapsePattern.Pattern, out pat))
                {
                    var ep = (ExpandCollapsePattern)pat;
                    if (ep.Current.ExpandCollapseState == ExpandCollapseState.Collapsed)
                        ep.Expand();
                    else
                        ep.Collapse();
                    return new Dictionary<string, object> { { "invoked", true }, { "strategy", "expand" } };
                }
            }
            catch { }
            return new Dictionary<string, object> { { "invoked", false }, { "strategy", "none" } };
        }

        static Dictionary<string, object> PasswordAt(int x, int y)
        {
            // A missed read is not "this is a normal field". The caller
            // refuses the write when this throws.
            AutomationElement el = AutomationElement.FromPoint(new System.Windows.Point(x, y));
            if (el == null)
                throw new InvalidOperationException("no control at the point");
            return new Dictionary<string, object> { { "password", el.Current.IsPassword } };
        }

        static Dictionary<string, object> FocusInfo()
        {
            AutomationElement el = null;
            try { el = AutomationElement.FocusedElement; }
            catch { }
            bool password = false;
            bool known = false;
            string text = "";
            string role = "";
            if (el != null)
            {
                try { role = el.Current.ControlType.ProgrammaticName.Replace("ControlType.", ""); } catch { }
                try { password = el.Current.IsPassword; known = true; } catch { }
                // A failed read must not copy the focused control's value out.
                if (!known)
                    password = true;
                if (!password)
                {
                    try
                    {
                        object pat;
                        if (el.TryGetCurrentPattern(ValuePattern.Pattern, out pat))
                        {
                            var vp = pat as ValuePattern;
                            if (vp != null) text = vp.Current.Value ?? "";
                        }
                    }
                    catch { }
                }
            }
            var node = new Dictionary<string, object> { { "password", password }, { "role", role } };
            if (!password && text != "") node["text"] = text;
            return node;
        }

        static Dictionary<string, object> SetValueAt(int x, int y, string text)
        {
            AutomationElement el = null;
            try { el = AutomationElement.FromPoint(new System.Windows.Point(x, y)); }
            catch { }
            if (el == null)
                return new Dictionary<string, object> { { "set", false }, { "strategy", "none" } };
            bool password;
            try { password = el.Current.IsPassword; }
            catch { return new Dictionary<string, object> { { "set", false }, { "strategy", "password" } }; }
            if (password)
                return new Dictionary<string, object> { { "set", false }, { "strategy", "password" } };
            object pat;
            try
            {
                if (el.TryGetCurrentPattern(ValuePattern.Pattern, out pat))
                {
                    var vp = pat as ValuePattern;
                    if (vp != null && !vp.Current.IsReadOnly)
                    {
                        vp.SetValue(text ?? "");
                        return new Dictionary<string, object> { { "set", true }, { "strategy", "set_value" } };
                    }
                }
            }
            catch { }
            return new Dictionary<string, object> { { "set", false }, { "strategy", "none" } };
        }

        static Dictionary<string, object> PatternAt(int x, int y, string kind)
        {
            AutomationElement el = null;
            try { el = AutomationElement.FromPoint(new System.Windows.Point(x, y)); }
            catch { }
            if (el == null)
                return new Dictionary<string, object> { { "invoked", false }, { "strategy", "none" } };
            object pat;
            try
            {
                if (kind == "select" && el.TryGetCurrentPattern(SelectionItemPattern.Pattern, out pat))
                {
                    ((SelectionItemPattern)pat).Select();
                    return new Dictionary<string, object> { { "invoked", true }, { "strategy", "select" } };
                }
                if (kind == "expand" && el.TryGetCurrentPattern(ExpandCollapsePattern.Pattern, out pat))
                {
                    var ep = (ExpandCollapsePattern)pat;
                    if (ep.Current.ExpandCollapseState == ExpandCollapseState.Collapsed)
                        ep.Expand();
                    else
                        ep.Collapse();
                    return new Dictionary<string, object> { { "invoked", true }, { "strategy", "expand" } };
                }
                if (kind == "scroll" && el.TryGetCurrentPattern(ScrollItemPattern.Pattern, out pat))
                {
                    ((ScrollItemPattern)pat).ScrollIntoView();
                    return new Dictionary<string, object> { { "invoked", true }, { "strategy", "scroll_into_view" } };
                }
                if (kind == "focus")
                {
                    el.SetFocus();
                    return new Dictionary<string, object> { { "invoked", true }, { "strategy", "focus" } };
                }
            }
            catch { }
            return new Dictionary<string, object> { { "invoked", false }, { "strategy", "none" } };
        }

        static ControlType MapRole(string role)
        {
            if (string.IsNullOrEmpty(role)) return null;
            switch (role.ToLowerInvariant())
            {
                case "button": return ControlType.Button;
                case "edit":
                case "textfield": return ControlType.Edit;
                case "text": return ControlType.Text;
                case "checkbox": return ControlType.CheckBox;
                case "combobox": return ControlType.ComboBox;
                case "list": return ControlType.List;
                case "listitem": return ControlType.ListItem;
                case "menu": return ControlType.Menu;
                case "menuitem": return ControlType.MenuItem;
                case "tab": return ControlType.Tab;
                case "tabitem": return ControlType.TabItem;
                case "tree": return ControlType.Tree;
                case "treeitem": return ControlType.TreeItem;
                case "window": return ControlType.Window;
                case "radiobutton": return ControlType.RadioButton;
                case "slider": return ControlType.Slider;
                case "hyperlink": return ControlType.Hyperlink;
                default: return null; // ControlType is a reference type
            }
        }
    }

    // Minimal JSON for our fixed request/response shapes (no external deps).
    static class JsonMini
    {
        public static Dictionary<string, object> ParseObject(string json)
        {
            // Very small parser for flat objects: {"op":"enum","window":"x","depth":3}
            var d = new Dictionary<string, object>(StringComparer.OrdinalIgnoreCase);
            if (string.IsNullOrEmpty(json)) return d;
            json = json.Trim();
            if (json.Length < 2 || json[0] != '{') return d;
            int i = 1;
            while (i < json.Length)
            {
                SkipWs(json, ref i);
                if (i >= json.Length || json[i] == '}') break;
                if (json[i] == ',') { i++; continue; }
                string key = ReadString(json, ref i);
                SkipWs(json, ref i);
                if (i < json.Length && json[i] == ':') i++;
                SkipWs(json, ref i);
                object val = ReadValue(json, ref i);
                if (key != null) d[key] = val;
            }
            return d;
        }

        public static string GetString(Dictionary<string, object> d, string key)
        {
            object v;
            if (d == null || !d.TryGetValue(key, out v) || v == null) return "";
            return Convert.ToString(v) ?? "";
        }

        public static int GetInt(Dictionary<string, object> d, string key, int def)
        {
            object v;
            if (d == null || !d.TryGetValue(key, out v) || v == null) return def;
            try { return Convert.ToInt32(v); }
            catch { return def; }
        }

        public static string Serialize(object obj)
        {
            var sb = new StringBuilder();
            Write(sb, obj);
            return sb.ToString();
        }

        static void Write(StringBuilder sb, object obj)
        {
            if (obj == null) { sb.Append("null"); return; }
            if (obj is bool)
            {
                sb.Append(((bool)obj) ? "true" : "false");
                return;
            }
            if (obj is int || obj is long || obj is double || obj is float)
            {
                sb.Append(Convert.ToString(obj, System.Globalization.CultureInfo.InvariantCulture));
                return;
            }
            if (obj is string)
            {
                WriteString(sb, (string)obj);
                return;
            }
            if (obj is Dictionary<string, object>)
            {
                var d = (Dictionary<string, object>)obj;
                sb.Append('{');
                bool first = true;
                foreach (var kv in d)
                {
                    if (!first) sb.Append(',');
                    first = false;
                    WriteString(sb, kv.Key);
                    sb.Append(':');
                    Write(sb, kv.Value);
                }
                sb.Append('}');
                return;
            }
            if (obj is System.Collections.IList)
            {
                var list = (System.Collections.IList)obj;
                sb.Append('[');
                for (int i = 0; i < list.Count; i++)
                {
                    if (i > 0) sb.Append(',');
                    Write(sb, list[i]);
                }
                sb.Append(']');
                return;
            }
            WriteString(sb, Convert.ToString(obj) ?? "");
        }

        static void WriteString(StringBuilder sb, string s)
        {
            sb.Append('"');
            if (s != null)
            {
                foreach (char c in s)
                {
                    switch (c)
                    {
                        case '"': sb.Append("\\\""); break;
                        case '\\': sb.Append("\\\\"); break;
                        case '\n': sb.Append("\\n"); break;
                        case '\r': sb.Append("\\r"); break;
                        case '\t': sb.Append("\\t"); break;
                        default:
                            if (c < 0x20) sb.AppendFormat("\\u{0:x4}", (int)c);
                            else sb.Append(c);
                            break;
                    }
                }
            }
            sb.Append('"');
        }

        static void SkipWs(string s, ref int i)
        {
            while (i < s.Length && char.IsWhiteSpace(s[i])) i++;
        }

        static string ReadString(string s, ref int i)
        {
            SkipWs(s, ref i);
            if (i >= s.Length || s[i] != '"') return null;
            i++;
            var sb = new StringBuilder();
            while (i < s.Length)
            {
                char c = s[i++];
                if (c == '"') break;
                if (c == '\\' && i < s.Length)
                {
                    char n = s[i++];
                    switch (n)
                    {
                        case '"': sb.Append('"'); break;
                        case '\\': sb.Append('\\'); break;
                        case 'n': sb.Append('\n'); break;
                        case 'r': sb.Append('\r'); break;
                        case 't': sb.Append('\t'); break;
                        case 'u':
                            if (i + 4 <= s.Length)
                            {
                                int code;
                                if (int.TryParse(s.Substring(i, 4), System.Globalization.NumberStyles.HexNumber, null, out code))
                                    sb.Append((char)code);
                                i += 4;
                            }
                            break;
                        default: sb.Append(n); break;
                    }
                }
                else sb.Append(c);
            }
            return sb.ToString();
        }

        static object ReadValue(string s, ref int i)
        {
            SkipWs(s, ref i);
            if (i >= s.Length) return null;
            char c = s[i];
            if (c == '"') return ReadString(s, ref i);
            if (c == '{')
            {
                // nested object — scan balanced braces as raw then recurse
                int start = i;
                int depth = 0;
                for (; i < s.Length; i++)
                {
                    if (s[i] == '{') depth++;
                    else if (s[i] == '}')
                    {
                        depth--;
                        if (depth == 0) { i++; break; }
                    }
                    else if (s[i] == '"')
                    {
                        i++;
                        while (i < s.Length)
                        {
                            if (s[i] == '\\') { i += 2; continue; }
                            if (s[i] == '"') break;
                            i++;
                        }
                    }
                }
                return ParseObject(s.Substring(start, i - start));
            }
            if (c == 't' && s.Substring(i).StartsWith("true")) { i += 4; return true; }
            if (c == 'f' && s.Substring(i).StartsWith("false")) { i += 5; return false; }
            if (c == 'n' && s.Substring(i).StartsWith("null")) { i += 4; return null; }
            // number
            int j = i;
            if (s[j] == '-') j++;
            while (j < s.Length && (char.IsDigit(s[j]) || s[j] == '.')) j++;
            string num = s.Substring(i, j - i);
            i = j;
            int iv;
            if (int.TryParse(num, out iv)) return iv;
            double dv;
            if (double.TryParse(num, System.Globalization.NumberStyles.Float, System.Globalization.CultureInfo.InvariantCulture, out dv)) return dv;
            return num;
        }
    }
}

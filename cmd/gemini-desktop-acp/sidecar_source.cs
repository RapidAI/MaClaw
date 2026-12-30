// Sidecar for gemini-desktop-acp: drives the Gemini for Windows desktop app
// through Windows UI Automation (UIA).
//
// Protocol: one JSON request per stdin line, one JSON response per stdout line.
// stdout is reserved for responses; diagnostics go to stderr.
//
// Control identification uses the UIA control names exposed by the Gemini for
// Windows app (zh-CN and the English names of the same controls). Every state
// decision (mode on/off, attached folder, menu open, busy) is read from UI
// Automation pattern state or control structure, never inferred from the
// content of a reply.

using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Windows.Automation;

static class Program
{
    static readonly string[] NewChatNames = { "发起新对话", "New chat" };
    static readonly string[] ChatModeNames = { "对话", "Chat" };
    static readonly string[] TaskModeNames = { "任务", "Task" };
    static readonly string[] FolderButtonNames = { "文件夹", "Folder" };
    static readonly string[] AddFolderNames = { "添加新文件夹", "Add new folder" };
    static readonly string[] SendNames = { "发送", "Send" };
    static readonly string[] StopNames = { "停止回答", "Stop response", "Stop answering" };
    static readonly string[] CopyNames = { "复制", "Copy" };
    static readonly string[] RemoveFolderNames = { "移除附加的文件夹", "Remove attached folder" };
    static readonly string[] ModeSelectorHints = { "模式选择器", "Model selector", "Model picker" };
    static readonly string[] PlaceholderTexts = { "问问 Gemini", "描述任务", "接着提问", "有什么需要我帮忙的吗？", "需要我为你做些什么？", "输入 @ 可使用关联应用、skill 等更多功能", "Ask Gemini", "Describe a task" };
    static readonly string[] FooterHints = { "Gemini 是一款 AI 工具", "Gemini can make mistakes", "Gemini may display inaccurate info" };
    static readonly string[] ModelSpeakerNames = { "Gemini 说", "Gemini says" };

    [DllImport("user32.dll")] static extern bool IsIconic(IntPtr hWnd);
    [DllImport("user32.dll")] static extern bool ShowWindow(IntPtr hWnd, int nCmdShow);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetWindowText(IntPtr hWnd, StringBuilder sb, int max);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetClassName(IntPtr hWnd, StringBuilder sb, int max);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr hWnd);
    [DllImport("user32.dll")] static extern bool IsWindow(IntPtr hWnd);
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint pid);
    [DllImport("user32.dll")] static extern bool EnumWindows(EnumProc cb, IntPtr lParam);
    [DllImport("user32.dll")] static extern IntPtr GetDlgItem(IntPtr hDlg, int nIDDlgItem);
    [DllImport("user32.dll", EntryPoint = "SendMessageW", CharSet = CharSet.Unicode)] static extern IntPtr SendMessageStr(IntPtr hWnd, uint msg, IntPtr wParam, string lParam);
    [DllImport("user32.dll", EntryPoint = "SendMessageW")] static extern IntPtr SendMessagePtr(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);
    [DllImport("user32.dll")] static extern bool PostMessage(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);
    [DllImport("user32.dll")] static extern bool EnumChildWindows(IntPtr hWndParent, EnumProc cb, IntPtr lParam);
    [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr hWnd, out RECT rect);
    [DllImport("user32.dll")] static extern bool ScreenToClient(IntPtr hWnd, ref POINT pt);
    [DllImport("user32.dll")] static extern IntPtr WindowFromPoint(POINT pt);
    [DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr hWnd, uint flags);
    [DllImport("user32.dll")] static extern bool SetWindowPos(IntPtr hWnd, IntPtr hWndInsertAfter, int x, int y, int cx, int cy, uint flags);

    [StructLayout(LayoutKind.Sequential)]
    struct RECT { public int Left, Top, Right, Bottom; }

    [StructLayout(LayoutKind.Sequential)]
    struct POINT { public int X, Y; }
    [DllImport("user32.dll", SetLastError = true)] static extern bool OpenClipboard(IntPtr hWndNewOwner);
    [DllImport("user32.dll", SetLastError = true)] static extern bool CloseClipboard();
    [DllImport("user32.dll", SetLastError = true)] static extern bool EmptyClipboard();
    [DllImport("user32.dll", SetLastError = true)] static extern IntPtr GetClipboardData(uint uFormat);
    [DllImport("user32.dll", SetLastError = true)] static extern IntPtr SetClipboardData(uint uFormat, IntPtr hMem);
    [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr GlobalAlloc(uint uFlags, UIntPtr dwBytes);
    [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr GlobalLock(IntPtr hMem);
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool GlobalUnlock(IntPtr hMem);
    [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr GlobalFree(IntPtr hMem);

    delegate bool EnumProc(IntPtr hWnd, IntPtr lParam);

    static int Main(string[] args)
    {
        // The protocol is UTF-8 on both pipes regardless of the Windows ANSI /
        // OEM code page. Console.ReadLine() follows the console input code page
        // (GBK on zh-CN), which turned UTF-8 Chinese prompts into mojibake inside
        // the Gemini composer; use explicit UTF-8 stream reader/writer instead.
        var utf8 = new UTF8Encoding(false);
        var reader = new StreamReader(Console.OpenStandardInput(), utf8, false, 65536);
        var writer = new StreamWriter(Console.OpenStandardOutput(), utf8, 65536);
        writer.AutoFlush = true;
        string line;
        while ((line = reader.ReadLine()) != null)
        {
            line = line.Trim();
            if (line.Length == 0) continue;
            Dictionary<string, object> resp;
            try
            {
                var req = JsonMini.ParseObject(line);
                resp = Handle(req);
            }
            catch (Exception ex)
            {
                resp = Err(ex.Message);
            }
            try
            {
                writer.WriteLine(JsonMini.Serialize(resp));
                writer.Flush();
            }
            catch (Exception ex)
            {
                Console.Error.WriteLine(ex.ToString());
            }
        }
        return 0;
    }

    static Dictionary<string, object> Ok() { return new Dictionary<string, object> { { "ok", true } }; }
    static Dictionary<string, object> Err(string msg) { return new Dictionary<string, object> { { "ok", false }, { "error", msg ?? "error" } }; }

    static Dictionary<string, object> Handle(Dictionary<string, object> req)
    {
        string op = JsonMini.GetString(req, "op");
        switch (op)
        {
            case "ping": return Ok();
            case "echo": { var d = Ok(); d["text"] = JsonMini.GetString(req, "text"); return d; }
            case "status": return OpStatus();
            case "restore_noactivate": return OpRestoreNoActivate();
            case "minimize": return OpMinimize();
            case "new_chat": return OpNewChat();
            case "select_mode": return OpSelectMode(JsonMini.GetString(req, "mode"));
            case "select_model": return OpSelectModel(JsonMini.GetString(req, "model"));
            case "folder_menu": return OpFolderMenu();
            case "folder_choose": return OpFolderChoose(JsonMini.GetString(req, "path"));
            case "folder_add": return OpFolderAdd(JsonMini.GetString(req, "path"));
            case "composer_set": return OpComposerSet(JsonMini.GetString(req, "text"));
            case "send_click": return OpClickNamed(SendNames, SendNames[0]);
            case "stop_click": return OpStopClick();
            case "copy_latest": return OpCopyLatest();
            case "reply_text": return OpReplyText();
            case "clip_get": return OpClipGet();
            case "clip_set": return OpClipSet(JsonMini.GetString(req, "text"));
            default: return Err("unknown op: " + op);
        }
    }

    // ---------------- window + tree access ----------------

    static IntPtr GeminiWindowHandle(out int pid)
    {
        pid = 0;
        IntPtr found = IntPtr.Zero;
        int bestPid = 0;
        bool haveBest = false;
        bool haveNamed = false;
        var geminiPids = new HashSet<uint>();
        foreach (var p in Process.GetProcessesByName("Gemini"))
        {
            // Process objects own native handles; every instance returned by
            // GetProcessesByName must be disposed, including on skip paths, or
            // a long-lived sidecar leaks handles on every UI read.
            try
            {
                int procId = p.Id;
                geminiPids.Add((uint)procId);
                IntPtr h = p.MainWindowHandle;
                if (h == IntPtr.Zero) continue;
                var sb = new StringBuilder(256);
                GetWindowText(h, sb, 256);
                bool named = sb.ToString().IndexOf("Gemini", StringComparison.OrdinalIgnoreCase) >= 0;
                if (named)
                {
                    if (!haveNamed) { haveNamed = true; haveBest = true; bestPid = procId; found = h; }
                }
                else if (!haveBest)
                {
                    haveBest = true; bestPid = procId; found = h;
                }
            }
            catch { }
            finally { try { p.Dispose(); } catch { } }
        }
        if (haveBest && found != IntPtr.Zero) { pid = bestPid; return found; }
        // MainWindowHandle can be zero (window not yet promoted, hidden owner
        // process, multiple top-level windows). Fall back to a visible top-level
        // Chromium window owned by any Gemini process, preferring a title that
        // names Gemini.
        IntPtr fallback = IntPtr.Zero;
        int fallbackPid = 0;
        if (geminiPids.Count > 0)
        {
            EnumWindows(delegate(IntPtr h, IntPtr l)
            {
                if (!IsWindowVisible(h)) return true;
                uint wpid = 0;
                GetWindowThreadProcessId(h, out wpid);
                if (!geminiPids.Contains(wpid)) return true;
                var cls = new StringBuilder(128);
                GetClassName(h, cls, 128);
                if (!cls.ToString().StartsWith("Chrome_WidgetWin", StringComparison.OrdinalIgnoreCase)) return true;
                var title = new StringBuilder(256);
                GetWindowText(h, title, 256);
                if (title.Length == 0) return true;
                string t = title.ToString();
                if (t.IndexOf("Gemini", StringComparison.OrdinalIgnoreCase) >= 0)
                {
                    fallback = h; fallbackPid = (int)wpid;
                    return false;
                }
                if (fallback == IntPtr.Zero) { fallback = h; fallbackPid = (int)wpid; }
                return true;
            }, IntPtr.Zero);
        }
        if (fallback != IntPtr.Zero) { pid = fallbackPid; return fallback; }
        return IntPtr.Zero;
    }

    sealed class Ui
    {
        public IntPtr Hwnd;
        public int Pid;
        public AutomationElement Root;
        public List<AutomationElement> All = new List<AutomationElement>();
    }

    static Ui LoadUi()
    {
        var ui = new Ui();
        int pid;
        ui.Hwnd = GeminiWindowHandle(out pid);
        ui.Pid = pid;
        if (ui.Hwnd == IntPtr.Zero) return ui;
        try { ui.Root = AutomationElement.FromHandle(ui.Hwnd); } catch { ui.Root = null; }
        if (ui.Root == null) return ui;
        try
        {
            var col = ui.Root.FindAll(TreeScope.Descendants, Condition.TrueCondition);
            foreach (AutomationElement el in col) ui.All.Add(el);
        }
        catch { }
        return ui;
    }

    static T Pat<T>(AutomationElement el, AutomationPattern p) where T : class
    {
        if (el == null) return null;
        try { return el.GetCurrentPattern(p) as T; } catch { return null; }
    }

    static string SafeName(AutomationElement el)
    {
        try { return (el.Current.Name ?? "").Trim(); } catch { return ""; }
    }

    static string ToggleOf(AutomationElement el)
    {
        var tp = Pat<TogglePattern>(el, TogglePattern.Pattern);
        if (tp == null) return "";
        try { return tp.Current.ToggleState.ToString(); } catch { return ""; }
    }

    static bool NameIn(string name, string[] list)
    {
        if (name == null) return false;
        string t = name.Trim();
        foreach (string n in list) if (string.Equals(t, n, StringComparison.OrdinalIgnoreCase)) return true;
        return false;
    }

    static bool NameContains(string name, string[] hints)
    {
        if (name == null) return false;
        foreach (string n in hints) if (name.IndexOf(n, StringComparison.OrdinalIgnoreCase) >= 0) return true;
        return false;
    }

    static bool InvokeEl(AutomationElement el)
    {
        var ip = Pat<InvokePattern>(el, InvokePattern.Pattern);
        if (ip != null) { try { ip.Invoke(); return true; } catch { } }
        var tp = Pat<TogglePattern>(el, TogglePattern.Pattern);
        if (tp != null) { try { tp.Toggle(); return true; } catch { } }
        var sp = Pat<SelectionItemPattern>(el, SelectionItemPattern.Pattern);
        if (sp != null) { try { sp.Select(); return true; } catch { } }
        return false;
    }

    // ---- fast background click ----
    // UIA pattern calls (Invoke/Toggle/Expand) on Chromium block the caller for
    // ~2s each, while a posted mouse message to the Chromium render-widget child
    // window is handled in ~0.1s. These helpers post WM_LBUTTONDOWN/UP at the
    // element's bounding-rect center, targeting Gemini's own child window (so an
    // overlapping foreground window never receives the click), and fall back to
    // the UIA pattern when the element is offscreen or no child window matches.

    static IntPtr FindRenderChildAt(IntPtr mainHwnd, int screenX, int screenY)
    {
        IntPtr found = IntPtr.Zero;
        try
        {
            EnumChildWindows(mainHwnd, delegate(IntPtr h, IntPtr l)
            {
                if (!IsWindowVisible(h)) return true;
                RECT rc;
                if (!GetWindowRect(h, out rc)) return true;
                if (screenX < rc.Left || screenX >= rc.Right || screenY < rc.Top || screenY >= rc.Bottom) return true;
                var sb = new StringBuilder(128);
                GetClassName(h, sb, 128);
                if (sb.ToString().StartsWith("Chrome_RenderWidgetHostHWND", StringComparison.OrdinalIgnoreCase))
                {
                    found = h;
                    return false;
                }
                return true;
            }, IntPtr.Zero);
        }
        catch { }
        return found;
    }

    static bool PostClick(AutomationElement el, IntPtr mainHwnd)
    {
        if (el == null || mainHwnd == IntPtr.Zero) return false;
        try
        {
            var cur = el.Current;
            if (cur.IsOffscreen) return false;
            var r = cur.BoundingRectangle;
            if (r.IsEmpty || r.Width <= 0 || r.Height <= 0) return false;
            int x = (int)Math.Round((r.Left + r.Right) / 2.0);
            int y = (int)Math.Round((r.Top + r.Bottom) / 2.0);
            IntPtr target = FindRenderChildAt(mainHwnd, x, y);
            if (target == IntPtr.Zero) return false;
            POINT pt = new POINT { X = x, Y = y };
            if (!ScreenToClient(target, ref pt)) return false;
            IntPtr lp = (IntPtr)(((pt.Y & 0xFFFF) << 16) | (pt.X & 0xFFFF));
            PostMessage(target, 0x0201, (IntPtr)1, lp);
            PostMessage(target, 0x0202, IntPtr.Zero, lp);
            return true;
        }
        catch { return false; }
    }

    static bool ActivateEl(AutomationElement el, IntPtr mainHwnd)
    {
        if (PostClick(el, mainHwnd)) return true;
        return InvokeEl(el);
    }

    static AutomationElement FindClickable(Ui ui, string[] names)
    {
        foreach (var el in ui.All)
        {
            try
            {
                var c = el.Current;
                if (c.ControlType != ControlType.Button && c.ControlType != ControlType.Hyperlink && c.ControlType != ControlType.ListItem) continue;
                if (!NameIn(c.Name, names)) continue;
                if (!c.IsEnabled) continue;
                if (Pat<InvokePattern>(el, InvokePattern.Pattern) == null && Pat<TogglePattern>(el, TogglePattern.Pattern) == null && Pat<SelectionItemPattern>(el, SelectionItemPattern.Pattern) == null) continue;
                return el;
            }
            catch { }
        }
        return null;
    }

    static bool HasRemoveFolder(Ui ui)
    {
        foreach (var el in ui.All)
        {
            try { var c = el.Current; if (c.ControlType == ControlType.Button && NameIn(c.Name, RemoveFolderNames)) return true; }
            catch { }
        }
        return false;
    }

    static bool HasFolderButton(Ui ui)
    {
        foreach (var el in ui.All)
        {
            try
            {
                var c = el.Current;
                if (c.ControlType == ControlType.Button && NameIn(c.Name, FolderButtonNames) && Pat<ExpandCollapsePattern>(el, ExpandCollapsePattern.Pattern) != null) return true;
            }
            catch { }
        }
        return false;
    }

    static AutomationElement FindModelButton(Ui ui)
    {
        foreach (var el in ui.All)
        {
            try
            {
                var c = el.Current;
                if (c.ControlType != ControlType.Button) continue;
                if (Pat<ExpandCollapsePattern>(el, ExpandCollapsePattern.Pattern) == null) continue;
                if (NameContains(c.Name, ModeSelectorHints)) return el;
            }
            catch { }
        }
        return null;
    }

    // ---------------- ops ----------------

    static Dictionary<string, object> OpStatus()
    {
        var ui = LoadUi();
        var d = Ok();
        d["found"] = ui.Root != null;
        d["pid"] = ui.Pid;
        d["hwnd"] = ui.Hwnd.ToInt64();
        if (ui.Root == null) return d;

        bool stop = false, send = false, removeFolder = false, hasComposer = false, hasNewChat = false;
        int copyCount = 0;
        string doc = "";
        string composerValue = "";
        string composerName = "";
        string modelLabel = "";
        string folderChip = "";
        AutomationElement chatBtn = null, taskBtn = null;
        var buttonNames = new List<string>();
        AutomationElement composer = null;

        foreach (var el in ui.All)
        {
            try
            {
                var c = el.Current;
                var ct = c.ControlType;
                if (ct == ControlType.Document)
                {
                    if (doc.Length == 0 && !string.IsNullOrEmpty(c.Name)) doc = c.Name;
                }
                else if (ct == ControlType.Edit)
                {
                    if (composer == null)
                    {
                        composer = el;
                        hasComposer = true;
                        composerName = c.Name ?? "";
                        var vp = Pat<ValuePattern>(el, ValuePattern.Pattern);
                        if (vp != null) { try { composerValue = vp.Current.Value ?? ""; } catch { } }
                    }
                }
                else if (ct == ControlType.Hyperlink)
                {
                    if (NameIn(c.Name, NewChatNames)) hasNewChat = true;
                }
                else if (ct == ControlType.Button)
                {
                    string nm = (c.Name ?? "").Trim();
                    buttonNames.Add(nm);
                    if (NameIn(nm, StopNames)) stop = true;
                    else if (NameIn(nm, SendNames)) send = true;
                    else if (NameIn(nm, CopyNames)) copyCount++;
                    else if (NameIn(nm, RemoveFolderNames)) removeFolder = true;
                    else if (NameIn(nm, ChatModeNames) && Pat<TogglePattern>(el, TogglePattern.Pattern) != null) chatBtn = el;
                    else if (NameIn(nm, TaskModeNames) && Pat<TogglePattern>(el, TogglePattern.Pattern) != null) taskBtn = el;
                    else if (Pat<ExpandCollapsePattern>(el, ExpandCollapsePattern.Pattern) != null && NameContains(nm, ModeSelectorHints)) modelLabel = nm;
                }
            }
            catch { }
        }

        if (removeFolder)
        {
            for (int i = 0; i < buttonNames.Count; i++)
            {
                if (NameIn(buttonNames[i], RemoveFolderNames) && i > 0) { folderChip = buttonNames[i - 1]; break; }
            }
        }

        d["iconic"] = IsIconic(ui.Hwnd);
        d["doc"] = doc;
        d["busy"] = stop;
        d["send"] = send;
        d["copyCount"] = copyCount;
        d["hasComposer"] = hasComposer;
        d["composerValue"] = composerValue;
        d["composerName"] = composerName;
        d["newChatPage"] = chatBtn != null && taskBtn != null;
        d["modeChatOn"] = chatBtn != null && ToggleOf(chatBtn) == "On";
        d["modeTaskOn"] = taskBtn != null && ToggleOf(taskBtn) == "On";
        d["folderAttached"] = removeFolder;
        d["folderChip"] = folderChip;
        d["modelLabel"] = modelLabel;
        d["hasNewChat"] = hasNewChat;
        return d;
    }

    static bool IsOwnWindowAt(IntPtr mainHwnd, int screenX, int screenY)
    {
        POINT pt = new POINT { X = screenX, Y = screenY };
        IntPtr h = WindowFromPoint(pt);
        if (h == IntPtr.Zero) return false;
        if (h == mainHwnd) return true;
        return GetAncestor(h, 2) == mainHwnd; // GA_ROOT
    }

    static Dictionary<string, object> OpRestoreNoActivate()
    {
        int pid;
        IntPtr hwnd = GeminiWindowHandle(out pid);
        if (hwnd == IntPtr.Zero) return Err("Gemini 窗口未找到");
        bool was = IsIconic(hwnd);
        if (was) ShowWindow(hwnd, 4); // SW_SHOWNOACTIVATE: restore without stealing focus
        for (int i = 0; i < 25 && IsIconic(hwnd); i++) Thread.Sleep(100);
        // A covered Chromium window stops rendering (an occluded window never
        // paints the new-chat page), so raise it above normal windows without
        // activating it: SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE|SWP_SHOWWINDOW.
        bool raised = false;
        if (!IsIconic(hwnd))
        {
            RECT rc;
            if (GetWindowRect(hwnd, out rc))
            {
                int cx = (rc.Left + rc.Right) / 2;
                int cy = (rc.Top + rc.Bottom) / 2;
                if (!IsOwnWindowAt(hwnd, cx, cy))
                {
                    // Raising without activation is not enough when another
                    // app covers the window: Chromium keeps treating it as
                    // occluded and throttles rendering. The TOPMOST->NOTOPMOST
                    // round-trip brings it above normal windows without
                    // activating it, so the user's foreground app keeps focus.
                    uint flags = 0x0002 | 0x0001 | 0x0010 | 0x0040;
                    SetWindowPos(hwnd, (IntPtr)(-1), 0, 0, 0, 0, flags); // HWND_TOPMOST
                    raised = SetWindowPos(hwnd, (IntPtr)(-2), 0, 0, 0, 0, flags); // HWND_NOTOPMOST
                    Thread.Sleep(150);
                    if (!IsOwnWindowAt(hwnd, cx, cy)) raised = SetWindowPos(hwnd, IntPtr.Zero, 0, 0, 0, 0, flags);
                }
            }
        }
        var d = Ok();
        d["restored"] = was && !IsIconic(hwnd);
        d["raised"] = raised;
        d["iconic"] = IsIconic(hwnd);
        return d;
    }

    static Dictionary<string, object> OpMinimize()
    {
        int pid;
        IntPtr hwnd = GeminiWindowHandle(out pid);
        if (hwnd == IntPtr.Zero) return Err("Gemini 窗口未找到");
        ShowWindow(hwnd, 6); // SW_MINIMIZE
        Thread.Sleep(200);
        var d = Ok();
        d["iconic"] = IsIconic(hwnd);
        return d;
    }

    static Dictionary<string, object> OpNewChat()
    {
        var ui = LoadUi();
        if (ui.Root == null) return Err("Gemini 窗口未找到");
        var el = FindClickable(ui, NewChatNames);
        if (el == null) return Err("未找到“发起新对话”入口");
        if (!ActivateEl(el, ui.Hwnd)) return Err("无法触发“发起新对话”");
        return Ok();
    }

    static string StructuralMode(Ui ui)
    {
        if (HasFolderButton(ui) || HasRemoveFolder(ui)) return "task";
        return "chat";
    }

    static Dictionary<string, object> OpSelectMode(string mode)
    {
        mode = (mode ?? "").Trim().ToLowerInvariant();
        if (mode != "chat" && mode != "task") return Err("mode 必须是 chat 或 task");
        string[] names = mode == "task" ? TaskModeNames : ChatModeNames;
        for (int attempt = 0; attempt < 24; attempt++)
        {
            var ui = LoadUi();
            if (ui.Root == null) return Err("Gemini 窗口未找到");
            AutomationElement btn = null;
            foreach (var el in ui.All)
            {
                try
                {
                    var c = el.Current;
                    if (c.ControlType != ControlType.Button) continue;
                    if (!NameIn(c.Name, names)) continue;
                    if (Pat<TogglePattern>(el, TogglePattern.Pattern) == null) continue;
                    btn = el; break;
                }
                catch { }
            }
            if (btn == null) return Err("未找到模式切换按钮（对话/任务），请确认当前是新对话页面");
            bool on = ToggleOf(btn) == "On";
            bool structural = StructuralMode(ui) == mode;
            if (on && structural)
            {
                var d = Ok(); d["mode"] = mode; return d;
            }
            if (!on)
            {
                // The posted click is asynchronous and can land before the
                // new-chat page finishes laying out, so re-post it until the
                // toggle reports On (a missed click leaves it Off).
                if (!ActivateEl(btn, ui.Hwnd)) return Err("切换模式失败");
                Thread.Sleep(150);
                continue;
            }
            // Toggle already On: wait for the structural marker (the task-mode
            // folder picker) to render instead of clicking again, which would
            // toggle the mode back off.
            Thread.Sleep(120);
        }
        return Err("切换模式未生效: " + mode);
    }

    static bool LabelMatchesModel(string name, string model)
    {
        if (string.IsNullOrEmpty(name)) return false;
        switch (model)
        {
            case "auto":
                return name.IndexOf("自动", StringComparison.OrdinalIgnoreCase) >= 0 || name.IndexOf("Auto", StringComparison.OrdinalIgnoreCase) >= 0;
            case "helium":
                return name.IndexOf("Helium", StringComparison.OrdinalIgnoreCase) >= 0;
            case "neon":
                return name.IndexOf("Neon", StringComparison.OrdinalIgnoreCase) >= 0;
            case "carbon":
                return name.IndexOf("Carbon", StringComparison.OrdinalIgnoreCase) >= 0;
            default:
                return name.IndexOf(model, StringComparison.OrdinalIgnoreCase) >= 0;
        }
    }

    static bool HasVisibleRadio(Ui ui)
    {
        foreach (var el in ui.All)
        {
            try
            {
                var c = el.Current;
                if (c.ControlType == ControlType.RadioButton && !c.IsOffscreen) return true;
            }
            catch { }
        }
        return false;
    }

    static bool WaitModelSelected(string model, int polls, out string label)
    {
        label = "";
        for (int i = 0; i < polls; i++)
        {
            Thread.Sleep(160);
            var u = LoadUi();
            var b = FindModelButton(u);
            string l = b != null ? SafeName(b) : "";
            if (!string.IsNullOrEmpty(l)) label = l;
            if (LabelMatchesModel(l, model) && !HasVisibleRadio(u)) return true;
        }
        return false;
    }

    static void CollapseModelMenu()
    {
        var u = LoadUi();
        var b = FindModelButton(u);
        if (b == null) return;
        var ep = Pat<ExpandCollapsePattern>(b, ExpandCollapsePattern.Pattern);
        try { if (ep != null && ep.Current.ExpandCollapseState == ExpandCollapseState.Expanded) ep.Collapse(); } catch { }
    }

    static Dictionary<string, object> OpSelectModel(string model)
    {
        model = (model ?? "").Trim().ToLowerInvariant();
        if (model.Length == 0) return Err("model 不能为空");
        string lastLabel = "";
        for (int attempt = 0; attempt < 2; attempt++)
        {
            var ui = LoadUi();
            if (ui.Root == null) return Err("Gemini 窗口未找到");
            AutomationElement btn = FindModelButton(ui);
            if (btn == null) return Err("未找到模型选择器按钮");
            string label = SafeName(btn);
            if (LabelMatchesModel(label, model))
            {
                var d = Ok(); d["changed"] = attempt > 0; d["label"] = label; return d;
            }
            lastLabel = label;
            var ep = Pat<ExpandCollapsePattern>(btn, ExpandCollapsePattern.Pattern);
            bool expanded = false;
            if (ep != null)
            {
                try { if (ep.Current.ExpandCollapseState == ExpandCollapseState.Expanded) expanded = true; } catch { }
            }
            if (!expanded && !PostClick(btn, ui.Hwnd))
            {
                try { if (ep != null) ep.Expand(); } catch (Exception ex) { return Err("展开模型选择器失败: " + ex.Message); }
            }

            AutomationElement target = null;
            for (int i = 0; i < 25 && target == null; i++)
            {
                Thread.Sleep(150);
                var u2 = LoadUi();
                foreach (var el in u2.All)
                {
                    try
                    {
                        var c = el.Current;
                        if (c.ControlType != ControlType.RadioButton) continue;
                        if (!LabelMatchesModel(c.Name, model)) continue;
                        target = el; break;
                    }
                    catch { }
                }
            }
            if (target == null)
            {
                // Collapse through a fresh tree: the old element may already be
                // stale after the menu re-rendered while polling.
                CollapseModelMenu();
                return Err("模型菜单中没有找到模型: " + model);
            }
            bool selected = PostClick(target, ui.Hwnd);
            if (!selected)
            {
                var sp = Pat<SelectionItemPattern>(target, SelectionItemPattern.Pattern);
                if (sp != null) { try { sp.Select(); selected = true; } catch { } }
            }
            if (!selected) selected = InvokeEl(target);
            if (!selected) return Err("选择模型失败: " + model);

            if (WaitModelSelected(model, 30, out lastLabel))
            {
                var d = Ok(); d["changed"] = true; d["label"] = lastLabel; return d;
            }
            // Not confirmed: collapse a still-open menu, then retry the whole
            // selection once (re-finding the radio in a fresh tree) instead of
            // reporting success while the button still names the old model.
            CollapseModelMenu();
        }
        return Err("模型切换未生效: 期望 " + model + "，当前标签“" + (lastLabel ?? "") + "”");
    }

    static Dictionary<string, object> OpFolderMenu()
    {
        for (int round = 0; round < 3; round++)
        {
            var ui = LoadUi();
            if (ui.Root == null) return Err("Gemini 窗口未找到");
            var d = Ok();
            if (HasRemoveFolder(ui))
            {
                d["attached"] = true;
                d["items"] = new List<object>();
                d["hasAdd"] = false;
                return d;
            }
            AutomationElement btn = null;
            foreach (var el in ui.All)
            {
                try
                {
                    var c = el.Current;
                    if (c.ControlType != ControlType.Button) continue;
                    if (!NameIn(c.Name, FolderButtonNames)) continue;
                    if (Pat<ExpandCollapsePattern>(el, ExpandCollapsePattern.Pattern) == null) continue;
                    btn = el; break;
                }
                catch { }
            }
            if (btn == null)
            {
                // The page can still be swapping controls right after the
                // mode toggle; retry before declaring the button missing.
                if (round < 2) { Thread.Sleep(200); continue; }
                return Err("未找到任务模式的“文件夹”按钮（请确认已切换到任务模式）");
            }
            var ep = Pat<ExpandCollapsePattern>(btn, ExpandCollapsePattern.Pattern);
            bool expanded = false;
            if (ep != null)
            {
                try { if (ep.Current.ExpandCollapseState == ExpandCollapseState.Expanded) expanded = true; } catch { }
            }
            if (!expanded && !PostClick(btn, ui.Hwnd))
            {
                try { if (ep != null) ep.Expand(); } catch (Exception ex) { return Err("展开文件夹菜单失败: " + ex.Message); }
            }

            var items = new List<object>();
            bool hasAdd = false;
            for (int i = 0; i < 12; i++)
            {
                Thread.Sleep(80);
                var u2 = LoadUi();
                items.Clear(); hasAdd = false;
                foreach (var el in u2.All)
                {
                    try
                    {
                        var c = el.Current;
                        if (c.ControlType == ControlType.ListItem && c.IsEnabled)
                        {
                            string nm = (c.Name ?? "").Trim();
                            if (nm.Length > 0 && !c.IsOffscreen) items.Add(nm);
                        }
                        else if (c.ControlType == ControlType.Button && NameIn(c.Name, AddFolderNames))
                        {
                            hasAdd = true;
                        }
                    }
                    catch { }
                }
                if (items.Count > 0 || hasAdd) break;
            }
            if (items.Count > 0 || hasAdd)
            {
                d["attached"] = false;
                d["items"] = items;
                d["hasAdd"] = hasAdd;
                return d;
            }
            // The posted click can land while the page is still settling (for
            // example right after the task-mode toggle); click again.
            Thread.Sleep(120);
        }
        return Err("文件夹菜单没有出现");
    }

    static string NormalizePath(string p)
    {
        if (p == null) return "";
        string t = p.Trim().Trim('"');
        while (t.Length > 1 && (t.EndsWith("\\") || t.EndsWith("/"))) t = t.Substring(0, t.Length - 1);
        return t;
    }

    static bool ItemMatches(string item, string target, string home)
    {
        if (string.IsNullOrEmpty(item) || string.IsNullOrEmpty(target)) return false;
        string t = NormalizePath(target);
        if (item.EndsWith(t, StringComparison.OrdinalIgnoreCase)) return true;
        string itemFwd = item.Replace('\\', '/');
        string tFwd = t.Replace('\\', '/');
        if (itemFwd.EndsWith(tFwd, StringComparison.OrdinalIgnoreCase)) return true;
        if (!string.IsNullOrEmpty(home))
        {
            string h = NormalizePath(home) + "\\";
            if (t.StartsWith(h, StringComparison.OrdinalIgnoreCase))
            {
                string tilde = ("~/" + t.Substring(h.Length).Replace('\\', '/'));
                if (itemFwd.EndsWith(tilde, StringComparison.OrdinalIgnoreCase)) return true;
            }
        }
        return false;
    }

    static Dictionary<string, object> OpFolderChoose(string path)
    {
        path = NormalizePath(path);
        if (path.Length == 0) return Err("path 不能为空");
        string home = "";
        try { home = Environment.GetFolderPath(Environment.SpecialFolder.UserProfile); } catch { }

        for (int round = 0; round < 2; round++)
        {
            var ui = LoadUi();
            if (ui.Root == null) return Err("Gemini 窗口未找到");
            if (HasRemoveFolder(ui))
            {
                var d0 = Ok(); d0["picked"] = true; d0["already"] = true; return d0;
            }
            bool sawMenu = false;
            foreach (var el in ui.All)
            {
                try
                {
                    var c = el.Current;
                    if (c.ControlType == ControlType.ListItem && c.IsEnabled)
                    {
                        sawMenu = true;
                        string nm = (c.Name ?? "").Trim();
                        if (!ItemMatches(nm, path, home)) continue;
                        bool chosen = PostClick(el, ui.Hwnd);
                        if (!chosen)
                        {
                            var sp = Pat<SelectionItemPattern>(el, SelectionItemPattern.Pattern);
                            if (sp != null) { try { sp.Select(); chosen = true; } catch { } }
                        }
                        if (!chosen) chosen = InvokeEl(el);
                        if (!chosen) continue;
                        for (int i = 0; i < 40; i++)
                        {
                            Thread.Sleep(90);
                            var u2 = LoadUi();
                            if (HasRemoveFolder(u2))
                            {
                                var d = Ok(); d["picked"] = true; d["name"] = nm; return d;
                            }
                        }
                        var d2 = Ok(); d2["picked"] = true; d2["name"] = nm; d2["attached"] = false; return d2;
                    }
                }
                catch { }
            }
            if (!sawMenu)
            {
                // The folder menu is not open; open it once and retry.
                OpFolderMenu();
                Thread.Sleep(100);
                continue;
            }
            break;
        }
        var d3 = Ok(); d3["picked"] = false; return d3;
    }

    static IntPtr FindDialog(int pid, IntPtr exclude)
    {
        IntPtr found = IntPtr.Zero;
        EnumWindows(delegate(IntPtr h, IntPtr l)
        {
            if (h == exclude) return true;
            uint wpid = 0;
            GetWindowThreadProcessId(h, out wpid);
            if ((int)wpid != pid) return true;
            if (!IsWindowVisible(h)) return true;
            var cls = new StringBuilder(128);
            GetClassName(h, cls, 128);
            if (cls.ToString() != "#32770") return true;
            found = h;
            return false;
        }, IntPtr.Zero);
        return found;
    }

    static string FindErrorDialogText(int pid, IntPtr mainDlg)
    {
        IntPtr msg = FindDialog(pid, mainDlg);
        if (msg == IntPtr.Zero) return "";
        var sb = new StringBuilder();
        try
        {
            var root = AutomationElement.FromHandle(msg);
            if (root != null)
            {
                var txts = root.FindAll(TreeScope.Descendants, new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Text));
                foreach (AutomationElement t in txts)
                {
                    try
                    {
                        string s = (t.Current.Name ?? "").Trim();
                        if (s.Length > 0)
                        {
                            if (sb.Length > 0) sb.Append(" ");
                            sb.Append(s);
                        }
                    }
                    catch { }
                }
            }
        }
        catch { }
        PostMessage(msg, 0x0111, (IntPtr)1, IntPtr.Zero); // WM_COMMAND IDOK
        Thread.Sleep(200);
        if (IsWindow(msg)) PostMessage(msg, 0x0010, IntPtr.Zero, IntPtr.Zero);
        return sb.ToString();
    }

    static Dictionary<string, object> OpFolderAdd(string path)
    {
        path = NormalizePath(path);
        if (path.Length == 0) return Err("path 不能为空");
        var ui = LoadUi();
        if (ui.Root == null) return Err("Gemini 窗口未找到");
        int pid = ui.Pid;
        var addBtn = FindClickable(ui, AddFolderNames);
        if (addBtn == null)
        {
            OpFolderMenu();
            Thread.Sleep(100);
            ui = LoadUi();
            addBtn = FindClickable(ui, AddFolderNames);
        }
        if (addBtn == null) return Err("未找到“添加新文件夹”按钮");
        if (!ActivateEl(addBtn, ui.Hwnd)) return Err("无法点击“添加新文件夹”");

        IntPtr dlg = IntPtr.Zero;
        for (int i = 0; i < 60 && dlg == IntPtr.Zero; i++)
        {
            Thread.Sleep(150);
            dlg = FindDialog(pid, IntPtr.Zero);
        }
        if (dlg == IntPtr.Zero)
        {
            // The picker can appear just after the wait window; never leave a
            // modal dialog behind to block the shared Gemini window.
            IntPtr late = FindDialog(pid, IntPtr.Zero);
            if (late != IntPtr.Zero)
            {
                PostMessage(late, 0x0010, IntPtr.Zero, IntPtr.Zero); // WM_CLOSE
                Thread.Sleep(200);
            }
            return Err("未出现系统文件夹选择对话框");
        }
        IntPtr edit = GetDlgItem(dlg, 1152);
        IntPtr okBtn = GetDlgItem(dlg, 1);
        if (edit == IntPtr.Zero || okBtn == IntPtr.Zero)
        {
            PostMessage(dlg, 0x0010, IntPtr.Zero, IntPtr.Zero);
            return Err("文件夹选择对话框结构不符合预期（找不到路径输入框或确认按钮）");
        }
        SendMessageStr(edit, 0x000C, IntPtr.Zero, path); // WM_SETTEXT
        Thread.Sleep(350);
        SendMessagePtr(okBtn, 0x00F5, IntPtr.Zero, IntPtr.Zero); // BM_CLICK

        bool closed = false;
        for (int i = 0; i < 80; i++)
        {
            Thread.Sleep(150);
            if (!IsWindow(dlg) || !IsWindowVisible(dlg)) { closed = true; break; }
        }
        if (!closed)
        {
            string msg = FindErrorDialogText(pid, dlg);
            IntPtr cancel = GetDlgItem(dlg, 2);
            if (cancel != IntPtr.Zero) PostMessage(cancel, 0x00F5, IntPtr.Zero, IntPtr.Zero);
            Thread.Sleep(200);
            if (IsWindow(dlg)) PostMessage(dlg, 0x0010, IntPtr.Zero, IntPtr.Zero);
            return Err(msg.Length > 0 ? msg : "文件夹选择对话框未确认（目录可能不存在或不可用）");
        }
        bool attached = false;
        for (int i = 0; i < 80; i++)
        {
            Thread.Sleep(200);
            var u2 = LoadUi();
            if (HasRemoveFolder(u2)) { attached = true; break; }
        }
        var d = Ok();
        d["added"] = true;
        d["attached"] = attached;
        return d;
    }

    static string NormNl(string s)
    {
        return (s ?? "").Replace("\r\n", "\n").Replace('\r', '\n');
    }

    static bool ValueMatches(string a, string b)
    {
        string na = NormNl(a), nb = NormNl(b);
        if (na == nb) return true;
        if (na.TrimEnd() == nb.TrimEnd()) return true;
        if (na.Replace('\u00a0', ' ') == nb.Replace('\u00a0', ' ')) return true;
        return false;
    }

    static Dictionary<string, object> OpComposerSet(string text)
    {
        var ui = LoadUi();
        if (ui.Root == null) return Err("Gemini 窗口未找到");
        AutomationElement composer = null;
        foreach (var el in ui.All)
        {
            try { if (el.Current.ControlType == ControlType.Edit) { composer = el; break; } }
            catch { }
        }
        if (composer == null) return Err("未找到 Gemini 输入框");
        var vp = Pat<ValuePattern>(composer, ValuePattern.Pattern);
        if (vp == null) return Err("Gemini 输入框不支持 ValuePattern");
        bool locked = false;
        try { locked = vp.Current.IsReadOnly; } catch { }
        if (locked) return Err("Gemini 输入框当前为只读");

        bool matched = false;
        string rb = "";
        for (int attempt = 0; attempt < 2 && !matched; attempt++)
        {
            try { vp.SetValue(text ?? ""); }
            catch (Exception ex) { return Err("写入输入框失败: " + ex.Message); }
            for (int i = 0; i < 20; i++)
            {
                if (i > 0) Thread.Sleep(60);
                try { rb = vp.Current.Value ?? ""; } catch { rb = ""; }
                if (ValueMatches(rb, text)) { matched = true; break; }
            }
        }
        var u2 = LoadUi();
        bool send = false;
        foreach (var el in u2.All)
        {
            try
            {
                var c = el.Current;
                if (c.ControlType == ControlType.Button && NameIn(c.Name, SendNames) && c.IsEnabled) { send = true; break; }
            }
            catch { }
        }
        if (!matched)
        {
            var bad = Err("输入框内容未按预期写入（期望长度 " + (text ?? "").Length + "，实际长度 " + (rb ?? "").Length + "）");
            bad["matched"] = false;
            bad["send"] = send;
            return bad;
        }
        var d = Ok();
        d["matched"] = true;
        d["send"] = send;
        return d;
    }

    static Dictionary<string, object> OpClickNamed(string[] names, string label)
    {
        var ui = LoadUi();
        if (ui.Root == null) return Err("Gemini 窗口未找到");
        var el = FindClickable(ui, names);
        if (el == null) return Err("未找到可用的“" + label + "”按钮");
        if (!ActivateEl(el, ui.Hwnd)) return Err("点击“" + label + "”失败");
        return Ok();
    }

    static Dictionary<string, object> OpStopClick()
    {
        var ui = LoadUi();
        if (ui.Root == null) return Err("Gemini 窗口未找到");
        var el = FindClickable(ui, StopNames);
        var d = Ok();
        if (el == null) { d["stopped"] = false; return d; }
        d["stopped"] = ActivateEl(el, ui.Hwnd);
        return d;
    }

    static Dictionary<string, object> OpCopyLatest()
    {
        var ui = LoadUi();
        if (ui.Root == null) return Err("Gemini 窗口未找到");
        var copies = new List<AutomationElement>();
        foreach (var el in ui.All)
        {
            try
            {
                var c = el.Current;
                if (c.ControlType == ControlType.Button && NameIn(c.Name, CopyNames) && c.IsEnabled) copies.Add(el);
            }
            catch { }
        }
        var d = Ok();
        if (copies.Count == 0)
        {
            d["invoked"] = false;
            d["copyCount"] = 0;
            return d;
        }
        var last = copies[copies.Count - 1];
        d["invoked"] = ActivateEl(last, ui.Hwnd);
        d["copyCount"] = copies.Count;
        return d;
    }

    static Dictionary<string, object> OpReplyText()
    {
        var ui = LoadUi();
        if (ui.Root == null) return Err("Gemini 窗口未找到");
        double winLeft = 0, winRight = 4000, winTop = 0, winBottom = 2000;
        try
        {
            var r = ui.Root.Current.BoundingRectangle;
            winLeft = r.Left; winRight = r.Right; winTop = r.Top; winBottom = r.Bottom;
        }
        catch { }
        double mainLeft = winLeft + (winRight - winLeft) * 0.30;
        double composerTop = winTop + (winBottom - winTop) * 0.80;
        double promptBottom = winTop;

        foreach (var el in ui.All)
        {
            try
            {
                var c = el.Current;
                var ct = c.ControlType;
                var r = c.BoundingRectangle;
                if (ct == ControlType.Edit)
                {
                    if (r.Top > winTop && r.Top < composerTop) composerTop = r.Top;
                }
                if (ct == ControlType.Text && !c.IsOffscreen && r.Width > 0)
                {
                    string nm = (c.Name ?? "").Trim();
                    if (nm.StartsWith("你说 ") || nm.StartsWith("You said "))
                    {
                        if (r.Bottom > promptBottom) promptBottom = r.Bottom;
                    }
                }
            }
            catch { }
        }

        var lines = new List<string>();
        foreach (var el in ui.All)
        {
            try
            {
                var c = el.Current;
                var ct = c.ControlType;
                var r = c.BoundingRectangle;
                if (ct != ControlType.Text && ct != ControlType.ListItem) continue;
                if (c.IsOffscreen || r.Width <= 0 || r.Height <= 0) continue;
                if (r.Left < mainLeft) continue;
                if (r.Top < promptBottom - 2) continue;
                if (r.Top >= composerTop - 6) continue;
                string nm = (c.Name ?? "").Trim();
                if (nm.Length == 0) continue;
                if (NameIn(nm, PlaceholderTexts) || NameIn(nm, ModelSpeakerNames)) continue;
                if (NameContains(nm, FooterHints)) continue;
                if (nm.StartsWith("你说 ") || nm.StartsWith("You said ")) continue;
                if (lines.Count > 0 && lines[lines.Count - 1] == nm) continue;
                lines.Add(nm);
            }
            catch { }
        }
        var d = Ok();
        d["text"] = string.Join("\n", lines.ToArray());
        return d;
    }

    // ---------------- clipboard (CF_UNICODETEXT) ----------------

    const uint CfUnicodeText = 13;
    const uint GmemMoveable = 0x0002;

    static bool OpenClipboardRetry()
    {
        for (int i = 0; i < 20; i++)
        {
            if (OpenClipboard(IntPtr.Zero)) return true;
            Thread.Sleep(25);
        }
        return false;
    }

    static Dictionary<string, object> OpClipGet()
    {
        if (!OpenClipboardRetry()) return Err("无法打开剪贴板");
        try
        {
            bool hasText = false;
            string text = "";
            IntPtr h = GetClipboardData(CfUnicodeText);
            if (h != IntPtr.Zero)
            {
                hasText = true;
                IntPtr ptr = GlobalLock(h);
                if (ptr != IntPtr.Zero)
                {
                    try { text = Marshal.PtrToStringUni(ptr) ?? ""; }
                    finally { GlobalUnlock(h); }
                }
            }
            var d = Ok();
            d["text"] = text;
            d["hasText"] = hasText;
            return d;
        }
        finally { CloseClipboard(); }
    }

    static Dictionary<string, object> OpClipSet(string text)
    {
        text = text ?? "";
        if (!OpenClipboardRetry()) return Err("无法打开剪贴板");
        try
        {
            if (!EmptyClipboard()) return Err("清空剪贴板失败");
            // Empty text means "leave no clipboard text": restoring a clipboard
            // that had no text before a turn must not leave an empty
            // CF_UNICODETEXT entry behind.
            if (text.Length == 0) return Ok();
            IntPtr h = GlobalAlloc(GmemMoveable, (UIntPtr)((text.Length + 1) * 2));
            if (h == IntPtr.Zero) return Err("分配剪贴板内存失败");
            IntPtr ptr = GlobalLock(h);
            if (ptr == IntPtr.Zero) { GlobalFree(h); return Err("锁定剪贴板内存失败"); }
            try
            {
                Marshal.Copy(text.ToCharArray(), 0, ptr, text.Length);
                Marshal.WriteInt16(ptr, text.Length * 2, 0);
            }
            finally { GlobalUnlock(h); }
            if (SetClipboardData(CfUnicodeText, h) == IntPtr.Zero)
            {
                GlobalFree(h);
                return Err("写入剪贴板失败");
            }
            return Ok();
        }
        finally { CloseClipboard(); }
    }
}

// Minimal JSON helper for the sidecar's flat request / JSON response shapes.
static class JsonMini
{
    public static Dictionary<string, object> ParseObject(string json)
    {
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
        try { return Convert.ToInt32(v); } catch { return def; }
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
        if (obj is bool) { sb.Append(((bool)obj) ? "true" : "false"); return; }
        if (obj is int || obj is long || obj is double || obj is float)
        {
            sb.Append(Convert.ToString(obj, CultureInfo.InvariantCulture));
            return;
        }
        if (obj is string) { WriteString(sb, (string)obj); return; }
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
                            if (int.TryParse(s.Substring(i, 4), NumberStyles.HexNumber, null, out code))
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
        if (c == 't' && string.CompareOrdinal(s, i, "true", 0, 4) == 0) { i += 4; return true; }
        if (c == 'f' && string.CompareOrdinal(s, i, "false", 0, 5) == 0) { i += 5; return false; }
        if (c == 'n' && string.CompareOrdinal(s, i, "null", 0, 4) == 0) { i += 4; return null; }
        int j = i;
        if (s[j] == '-') j++;
        while (j < s.Length && (char.IsDigit(s[j]) || s[j] == '.')) j++;
        string num = s.Substring(i, j - i);
        i = j;
        int iv;
        if (int.TryParse(num, out iv)) return iv;
        double dv;
        if (double.TryParse(num, NumberStyles.Float, CultureInfo.InvariantCulture, out dv)) return dv;
        return num;
    }
}

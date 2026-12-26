// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Collections;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.RegularExpressions;
using System.Linq;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;

internal sealed partial class FloatingWindow : Form {
    readonly JavaScriptSerializer json = new JavaScriptSerializer { MaxJsonLength = 8388608 };
    readonly HttpClient markdownExportHttp = new HttpClient(new HttpClientHandler { UseProxy = false }) { Timeout = TimeSpan.FromMinutes(10) };
    readonly HttpClient http = new HttpClient(new HttpClientHandler { UseProxy = false });
    readonly string root, url, data;
    string token, refresh;
    readonly System.Threading.SemaphoreSlim refreshGate = new System.Threading.SemaphoreSlim(1,1);
    readonly ComboBox projects = new ComboBox { Dock = DockStyle.Fill, DropDownStyle = ComboBoxStyle.DropDownList, DisplayMember = "Title" };
    readonly TextBox entry = new TextBox { Dock = DockStyle.Fill, AccessibleName = "新事项名称" };
    readonly ComboBox entryPriority = new ComboBox { Dock = DockStyle.Fill, DropDownStyle = ComboBoxStyle.DropDownList, AccessibleName = "新事项优先级" };
    readonly TextBox search = new TextBox { Dock = DockStyle.Fill, AccessibleName = "查找事项" };
    readonly Button newTaskButton = new Button { Text = "新事项", AutoSize = false, Width = 66, AccessibleName = "添加新事项" };
    readonly FlowLayoutPanel bottomActions = new FlowLayoutPanel { Dock = DockStyle.Fill, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, WrapContents = false, FlowDirection = FlowDirection.LeftToRight, Margin = Padding.Empty };
    readonly TaskTreeView tasks = new TaskTreeView { Dock = DockStyle.Fill, HideSelection = false, ShowLines = true, ShowRootLines = true, ShowPlusMinus = true, ShowNodeToolTips = true, Indent = 20, ItemHeight = 28, AccessibleName = "任务与子任务" };
    readonly HashSet<long> collapsedTasks = new HashSet<long>();
    readonly Label status = new Label { Dock = DockStyle.Fill, AutoEllipsis = true, TextAlign = ContentAlignment.MiddleLeft };
    readonly CheckBox showCompleted = new CheckBox { Text = "显示已完成", AutoSize = true, Dock = DockStyle.Fill };
    readonly CheckBox singleLine = new CheckBox { Text = "单行显示", AutoSize = true, Dock = DockStyle.Fill, AccessibleName = "任务单行显示" };
    readonly CheckBox pin = new CheckBox { Text = "置顶", Checked = true, AutoSize = true };
    readonly TableLayoutPanel content = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 1, RowCount = 6, Padding = new Padding(12, 0, 12, 10) };
    readonly Timer timer = new Timer { Interval = 1000 };
    readonly NotifyIcon tray = new NotifyIcon { Text = "TaskTrace · 悬浮事项", Visible = false };
    ToolStripMenuItem startWithWindowsMenu;
    bool updatingStartWithWindowsMenu;
    bool busy, rendering, collapsed, closing, completionPending, projectsDirty = true;
    bool autoSaveEnabled = true;
    int autoSaveSeconds = 30;
    int defaultPriority = 7;
    bool grayCompleted = true;
    bool strikeCompleted;
    int completedHideDelayMinutes;
    DateTime completedHideRefreshAfterUtc = DateTime.MaxValue;
    readonly Dictionary<long,DateTime> recentlyCompletedTasks = new Dictionary<long,DateTime>();
    readonly Dictionary<string,DateTime> recentlyCompletedOutstanding = new Dictionary<string,DateTime>();
    int page = 1, total, expandedHeight = 560;
    readonly bool selfTest;
    bool allowExit, simpleMode;
    FlowLayoutPanel toolbar;
    TableLayoutPanel addRow, searchRow, projectRow;
    bool fullLayoutRefreshQueued;
    Rectangle fullBounds;
    Size simpleSize = new Size(300, 380);
    readonly Button restoreSimple = new Button { Text = "完整", AutoSize = true, Visible = false };
    readonly Button minimizeSimple = new Button { Text = "最小化", AutoSize = true, Visible = false };
    readonly ToolTip progressTip = new ToolTip { AutoPopDelay = 20000, InitialDelay = 300, ReshowDelay = 200 };
    readonly Timer hoverTimer = new Timer { Interval = 400 };
    TreeNode hoverNode;
    internal sealed class TaskNode : TreeNode { public int CurrentTextLength, ReminderCount; public string LocalColorKey="",EffectiveColorKey=""; public TaskNode(string text) : base(text) {} }
    internal sealed class OutstandingLeaf { public long TaskId; public string Id, Html, NoteHtml, CompletedAt, ReminderAt, RepeatRule, LocalColorKey="", EffectiveColorKey=""; public string ImageSummaryHtml,ImageSummaryNote; public int CachedImageCount=-1; public bool Done; public int Priority=7, Completion, CurrentTextLength; }
    sealed class PendingItem {
        public string Id, Html, NoteHtml, CompletedAt, ReminderAt, RepeatRule; public int Number, Completion; public bool Done; public int Priority=7;
        public PendingItem Copy(){return (PendingItem)MemberwiseClone();}
        public string DisplayText(string origin) { return Number + ". [P"+Priority+"] " + OutstandingText(Html,NoteHtml,origin) + (Done?"（已完成）":""); }
        public override string ToString() { return DisplayText(null); }
    }
    sealed class SharedList { public long CommentId; public List<PendingItem> Items = new List<PendingItem>(); public List<PendingItem> OriginalItems; }
    sealed class SharedItemMarkup { public string Attrs, Body; }
    const string SharedHeading = "TaskTrace 遗留事项清单";
    const string SharedTypeMarker = "data-tasktrace-comment-type=\"outstanding\"";

    sealed class Project { public long Id; public string Title { get; set; } }
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr SendMessage(IntPtr window, uint message, IntPtr wParam, string text);
    static void Hint(TextBox input, string text) { input.HandleCreated += delegate { SendMessage(input.Handle, 0x1501, new IntPtr(1), text); }; }
    static readonly Color Blue = Color.FromArgb(36, 94, 210);
    static Font AdaptiveUiFont() {
        var system = SystemFonts.MessageBoxFont;
        return new Font(system.FontFamily, Math.Max(9F, system.SizeInPoints), FontStyle.Regular, GraphicsUnit.Point);
    }
    static Form DpiDialog(Form dialog) {
        dialog.AutoScaleDimensions = new SizeF(96F, 96F);
        dialog.AutoScaleMode = AutoScaleMode.Dpi;
        return dialog;
    }

    static async Task ShowEditorWindowAsync(Form dialog, IWin32Window owner) {
        var closed = new TaskCompletionSource<bool>();
        FormClosedEventHandler handler = null;
        handler = delegate {
            dialog.FormClosed -= handler;
            closed.TrySetResult(true);
        };
        dialog.FormClosed += handler;
        try {
            var ownerForm = owner as Form;
            if(ownerForm != null && !ownerForm.IsDisposed) {
                var ownerBounds = ownerForm.Bounds;
                var area = Screen.FromRectangle(ownerBounds).WorkingArea;
                dialog.StartPosition = FormStartPosition.Manual;
                dialog.Location = new Point(
                    Math.Max(area.Left, Math.Min(ownerBounds.Left + (ownerBounds.Width - dialog.Width) / 2, area.Right - dialog.Width)),
                    Math.Max(area.Top, Math.Min(ownerBounds.Top + (ownerBounds.Height - dialog.Height) / 2, area.Bottom - dialog.Height)));
            }
            dialog.Show();
            dialog.Activate();
            await closed.Task;
        } finally {
            dialog.FormClosed -= handler;
        }
    }

    [STAThread] static int Main(string[] args) {
        Application.SetUnhandledExceptionMode(UnhandledExceptionMode.CatchException);
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        try {
            if (args.Length < 2) throw new Exception("请通过 TaskTrace.exe 启动 TaskTrace。");
            Uri address;
            if (!Uri.TryCreate(args[0], UriKind.Absolute, out address) || address.Scheme != "http" || address.Host != "127.0.0.1") throw new Exception("悬浮窗仅支持本机工作区。");
            FloatingWindow window=null;
            string errorDirectory=Path.GetFullPath(args.Length>2?args[2]:Path.Combine(args[1],"data"));
            using(var errors=new FloatingRuntimeErrors(errorDirectory,delegate(Exception error){if(window!=null && !window.IsDisposed && !window.closing)FloatingUi.Post(window,delegate{window.ReportRuntimeError(error);});}))
            using(window=new FloatingWindow(args[0],args[1],errorDirectory,args.Length>3 && args[3]=="--self-test",args.Length>3 && args[3]=="--open-browser"))Application.Run(window);
            return Environment.ExitCode;
        } catch (Exception e) { MessageBox.Show(e.Message, "TaskTrace", MessageBoxButtons.OK, MessageBoxIcon.Error); return 1; }
    }
    FloatingWindow(string address, string directory, string dataDirectory, bool test, bool openBrowser) {
        url = address; root = directory; data = Path.GetFullPath(dataDirectory); selfTest = test;
        AutoScaleDimensions = new SizeF(96F, 96F); AutoScaleMode = AutoScaleMode.Dpi;
        var session = ReadObject(File.ReadAllText(Path.Combine(data, "local-session.json")));
        token = (string)session["token"]; refresh = (string)session["refresh_token"];
        http.Timeout = System.Threading.Timeout.InfiniteTimeSpan;
        Icon = Icon.ExtractAssociatedIcon(Application.ExecutablePath);
        tray.Icon = Icon; tray.Visible = true;
        ShowInTaskbar = false; Text = "TaskTrace"; Font = AdaptiveUiFont();
        BackColor = Color.FromArgb(247, 249, 252); ForeColor = Color.FromArgb(31, 41, 55);
        Size = new Size(400, 560); MinimumSize = new Size(350, 420); TopMost = true; StartPosition = FormStartPosition.Manual;
        var area = Screen.PrimaryScreen.WorkingArea; Location = new Point(area.Right - Width - 24, area.Top + 60);
        LoadBounds(); LoadAutoSaveSettings(); LoadLocalAppearance(); tasks.StrikeCompleted=strikeCompleted; LoadTreePreferences(); status.Click += delegate { ShowErrorDetails(); }; KeyPreview = true;
        toolbar = new FlowLayoutPanel { Dock = DockStyle.Top, AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, Padding = new Padding(9, 6, 3, 0), WrapContents = true, FlowDirection = FlowDirection.LeftToRight };
        var full = new Button { Text = "网页界面", AutoSize = true };
        var simple = new Button { Text = "简洁模式", AutoSize = true };
        simple.Click += delegate { SetSimpleMode(true); };
        foreach(Control control in new Control[] { full, simple, sortOptions }) {
            control.Margin = new Padding(0, 0, 6, 6);
            // FlowLayoutPanel centers each control vertically within its wrapped row.
            control.Anchor = AnchorStyles.Left;
        }
        newTaskButton.BackColor=Blue;newTaskButton.ForeColor=Color.White;newTaskButton.FlatStyle=FlatStyle.Flat;
        newTaskButton.Click+=delegate {ShowNewTaskEditor();};
        toolbar.Controls.AddRange(new Control[] { full, simple, sortOptions });
        tasks.ShowNodeToolTips = false;
        tasks.MouseMove += delegate(object sender, MouseEventArgs e) { var node = tasks.GetNodeAt(e.Location); if(!dragging && node != hoverNode) { hoverTimer.Stop(); progressTip.Hide(tasks); hoverNode = node; if(node != null && node.Tag is long) hoverTimer.Start(); } };
        tasks.MouseLeave += delegate { hoverTimer.Stop(); hoverNode = null; progressTip.Hide(tasks); };
        hoverTimer.Tick += async delegate {
            hoverTimer.Stop(); var node = hoverNode;
            if(node == null || !(node.Tag is long)) return;
            try {
                var history = DailyHistory(await ReadHistory((long)node.Tag));
                var latest = history.FirstOrDefault();
                string progress = latest == null ? "暂无每日进展" : DayOf(latest) + "：" + String.Join("\r\n",history.Where(note=>DayOf(note)==DayOf(latest)).OrderBy(note=>Convert.ToInt64(note["id"])).Select(note=>Plain(ProgressDisplayBody((string)note["comment"]))));
                string text = tasks.CurrentTaskText(node) + "\r\n\r\n" + progress;
                if(text.Length > 1500) text = text.Substring(0, 1500) + "…";
                var surface=hoverSurface??(Control)taskSurface;
                if(!closing && node == hoverNode && node.TreeView == tasks) progressTip.Show(text, surface, surface.PointToClient(Cursor.Position).X + 12, surface.PointToClient(Cursor.Position).Y + 18, 20000);
            } catch { if(!closing && node == hoverNode) {var surface=hoverSurface??(Control)taskSurface;progressTip.Show("进展读取失败，请重新悬停重试。", surface, 20, 20, 5000);} }
        };
        content.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
        content.RowStyles.Add(new RowStyle(SizeType.Absolute, 34));
        content.RowStyles.Add(new RowStyle(SizeType.Absolute, 0));
        content.RowStyles.Add(new RowStyle(SizeType.AutoSize, 0));
        content.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
        content.RowStyles.Add(new RowStyle(SizeType.Absolute, 34));
        content.RowStyles.Add(new RowStyle(SizeType.Absolute, 0));
        projectRow = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 3, RowCount = 1, Margin = Padding.Empty };
        projectRow.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
        projectRow.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 112));
        projectRow.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 88));
        projectRow.Controls.Add(projects, 0, 0); projectRow.Controls.Add(displayStatusButton, 1, 0); projectRow.Controls.Add(singleLine, 2, 0);
        content.Controls.Add(projectRow, 0, 0);
        InitializeDisplayStatusFilter();
        showCompleted.CheckedChanged += async delegate { RefreshDisplayStatusMenu(); if(!rendering) { page = 1; SaveBounds(); await Reload(); } };
        singleLine.CheckedChanged += async delegate { await ChangeTaskTreeLayout(); };
        Hint(entry, "输入事项，按回车新增"); Hint(search, "搜索当前项目");
        InitializePriorityChoice(entryPriority, defaultPriority);
        addRow = TaskCreationRow(entry, entryPriority, "新事项名称", "添加事项", async delegate { await AddTask(); });
        AddBulkButton(addRow,async delegate{await ShowBulkRootTasks();});
        addRow.Visible=false;
        InitializeNewTaskEntryDismissal();
        content.Controls.Add(addRow, 0, 1);
        searchRow=CreateFilterRow();
        content.Controls.Add(searchRow, 0, 2);
        tasks.Font=Font;taskSurface.Font=Font;tasks.BorderStyle = BorderStyle.FixedSingle; InitializeInteractions(); InitializeSimpleOutstanding(); InitializeTaskSurface(); ApplyTaskTreeLayout();
        content.Controls.Add(taskSurface, 0, 3);
        var progressButton = new Button { Text = "记录进展", AutoSize = false, Width = 72 };
        progressButton.Click += delegate { ShowProgress(); };
        var childrenButton = new Button { Text = "新任务", AutoSize = false, Width = 66 };
        childrenButton.Click += async delegate { await ShowSubtasks(); };
        fullAddOutstanding.AutoSize=false;fullAddOutstanding.Width=66;
        foreach(Control action in new Control[] {progressButton,newTaskButton,childrenButton,fullAddOutstanding}) {action.Height=27;action.Margin=new Padding(0,3,6,3);}
        fullAddOutstanding.Margin=new Padding(0,3,0,3);
        bottomActions.Controls.AddRange(new Control[] { progressButton, newTaskButton, childrenButton, fullAddOutstanding }); content.Controls.Add(bottomActions, 0, 4);
        content.Controls.Add(status, 0, 5); InitializeStatusRow(); Controls.Add(content); Controls.Add(toolbar);
        full.Click += async delegate { await OpenFull(); };
        pin.CheckedChanged += delegate { TopMost = pin.Checked; SaveBounds(); };
        projects.SelectedIndexChanged += async delegate { if (!rendering) { page = 1; SaveBounds(); await Reload(); } };
        entry.KeyDown += async delegate(object sender, KeyEventArgs e) { if(e.KeyCode == Keys.Enter) { e.SuppressKeyPress = true; await AddTask(); } };
        search.KeyDown += async delegate(object sender, KeyEventArgs e) { if(e.KeyCode == Keys.Enter) { e.SuppressKeyPress = true; page = 1; await ApplySearchFilter(); } };
        KeyDown += async delegate(object sender, KeyEventArgs e) { if(e.KeyCode == Keys.F5) { e.Handled = true; projectsDirty = true; await Reload(); } };
        tasks.CompletionClicked = delegate(TreeNode node) {
            if(rendering || busy || closing || completionPending || node==null || (!(node.Tag is long) && !(node.Tag is OutstandingLeaf)) || node.TreeView!=tasks)return;
            completionPending=true;
            FloatingUi.Post(this,new Action(async delegate {
                try {
                    var leaf=node.Tag as OutstandingLeaf;
                    if(leaf!=null)await CompleteOutstanding(leaf,!leaf.Done);else await Complete(Convert.ToInt64(node.Tag),!node.Checked);
                } finally {completionPending=false;}
            }));
        };
        tasks.NodeDoubleClicked = delegate(TreeNode node) {
            if(node.Tag is OutstandingLeaf) {var item=(OutstandingLeaf)node.Tag;ShowOutstandingItem(item.TaskId,item.Id);}
            else if(node.Tag is long) { tasks.SelectedNode = node; ShowProgress(); }
        };
        tasks.AfterCollapse += delegate(object sender, TreeViewEventArgs e) {
            if(!rendering && !singleLine.Checked && e.Node.Tag is long && search.Text.Trim().Length == 0) { collapsedTasks.Add(Convert.ToInt64(e.Node.Tag)); SaveTreePreferences(); }
        };
        tasks.AfterExpand += delegate(object sender, TreeViewEventArgs e) {
            if(!rendering && !singleLine.Checked && e.Node.Tag is long && search.Text.Trim().Length == 0) { collapsedTasks.Remove(Convert.ToInt64(e.Node.Tag)); SaveTreePreferences(); }
        };
        tasks.BeforeCollapse += delegate(object sender, TreeViewCancelEventArgs e) { if(singleLine.Checked && !rendering && e.Node.Tag is long)e.Cancel=true; };
        // Both close and minimize keep the application available only in the notification area.
        Resize += delegate { if(!closing && WindowState == FormWindowState.Minimized) HideToTray(); else QueueFullLayoutRefresh(); };
        tray.DoubleClick += delegate { RestoreWindow(); };
        var menu = new ContextMenuStrip();
        menu.Items.Add("显示悬浮窗", null, delegate { RestoreWindow(); });
        menu.Items.Add("网页界面", null, async delegate { await OpenFull(); });
        InitializeEdgeHide(menu);
        InitializeStartWithWindows(menu);
        var quickAlarms = new FloatingQuickAlarms(data, Font, Icon);
        menu.Items.Add(quickAlarms.Menu);
        InitializeQuickMemo(menu);
        Disposed += delegate { quickAlarms.Dispose(); };
        menu.Items.Add("打开程序路径", null, delegate {
            try { Process.Start(new ProcessStartInfo(root) { UseShellExecute = true }); }
            catch(Exception e) { MessageBox.Show(this, "无法打开程序路径。\r\n\r\n" + e.Message, "TaskTrace", MessageBoxButtons.OK, MessageBoxIcon.Warning); }
        });
        InitializeTeamSyncMenu(menu);
        InitializeUpdates(menu);
        InitializeTrayExit(menu); tray.ContextMenuStrip = menu;
        InitializeSimpleModeRecovery(menu);
        InitializeCaptionSettings();
        InitializeAutoRefresh();
        InitializeReminders();
        Shown += async delegate { ApplyDpiMetrics(); await Reload();
            if(!selfTest) try { var prefs = ReadObject(File.ReadAllText(Path.Combine(data, "simple-window.json"))); simpleSize = new Size(Math.Max(160, Convert.ToInt32(prefs["width"])), Math.Max(120, Convert.ToInt32(prefs["height"]))); if(Convert.ToBoolean(prefs["enabled"])) SetSimpleMode(true); } catch { }
            timer.Start(); if(selfTest) await TestFlow(); else if(openBrowser) await OpenFull(); };
        FormClosing += delegate(object sender, FormClosingEventArgs e) {
            if(e.Cancel)return;
            if(e.CloseReason == CloseReason.UserClosing && !allowExit) {
                e.Cancel = true; HideToTray();
                return;
            }
            closing = true; timer.Stop(); quickAlarms.Dispose(); DisposeReminders(); SaveSimpleMode(); SaveBounds(); tray.Visible = false;
        };
    }
    bool trayExitPending;
    void InitializeTrayExit(ContextMenuStrip menu) {
        menu.Items.Add("退出 TaskTrace",null,async delegate {
            if(trayExitPending || closing || IsDisposed)return;
            trayExitPending=true;
            try {
                // Progress and outstanding editors have independent taskbar windows.
                // Closing the main message loop never calls their FormClosing guards.
                var discard=await PrepareUnsavedContentForUpdate(true);
                if(discard==null || closing || IsDisposed)return;
                FormClosedEventHandler confirmed=delegate {
                    foreach(var drop in discard)try{drop();}catch(Exception e){FloatingRuntimeErrors.Report(e,"清理草稿");}
                };
                // A failed quick-memo save can still cancel this close.
                FormClosed+=confirmed;
                try {allowExit=true;Close();}
                finally {FormClosed-=confirmed;if(!IsDisposed && !closing)allowExit=false;}
            } finally {trayExitPending=false;}
        });
    }
    [DllImport("user32.dll")] static extern bool ReleaseCapture();
    protected override void WndProc(ref Message message) {
        // Compact mode is a user-sized widget, not a maximizable desktop surface.
        if(simpleMode && message.Msg==0x0112 && (message.WParam.ToInt64()&0xFFF0)==0xF030) {
            message.Result=IntPtr.Zero;return;
        }
        base.WndProc(ref message);
        if(simpleMode && message.Msg == 0x84) {
            var point = PointToClient(Cursor.Position);
            bool left = point.X < 7, right = point.X >= ClientSize.Width - 7, top = point.Y < 7, bottom = point.Y >= ClientSize.Height - 7;
            if(top) message.Result = new IntPtr(left ? 13 : right ? 14 : 12);
            else if(bottom) message.Result = new IntPtr(left ? 16 : right ? 17 : 15);
            else if(left || right) message.Result = new IntPtr(left ? 10 : 11);
        }
        if(message.Msg == 0x02E0 && IsHandleCreated && !closing) FloatingUi.Post(this,new Action(ApplyDpiMetrics));
        HandleEdgeHideWindowMessage(message.Msg);
        RefreshCaptionSettings(message.Msg);
    }
    protected override void OnHandleDestroyed(EventArgs e) {
        fullLayoutRefreshQueued=captionSettingsPaintQueued=simpleRestoreLayoutQueued=false;
        base.OnHandleDestroyed(e);
    }
    void ApplyDpiMetrics() {
        if(IsDisposed || !IsHandleCreated)return;
        int dpi=96;using(var graphics=CreateGraphics())dpi=Math.Max(96,(int)Math.Round(graphics.DpiX));
        tasks.ItemHeight=Math.Max(28,(int)Math.Round(28d*dpi/96d));
        tasks.Indent=Math.Max(20,(int)Math.Round(20d*dpi/96d));
        taskSurface.Rebuild(true);
        QueueFullLayoutRefresh();
    }
    static string Plain(string html) {
        string value = Regex.Replace(html ?? "", @"<br\s*/?>|</p>|</div>|</li>", "\r\n", RegexOptions.IgnoreCase);
        return WebUtility.HtmlDecode(Regex.Replace(value, "<[^>]+>", "")).Trim();
    }
    async Task<List<Dictionary<string,object>>> ReadHistory(long id) {
        var notes = new List<Dictionary<string,object>>();
        for(int pageIndex=1; ;pageIndex++) {
            var result = await Api("GET", "/tasks/"+id+"/comments?per_page=100&page="+pageIndex+"&order_by=desc", null);
            object items,pages;int pageCount;
            if(result==null || !result.TryGetValue("items",out items) || !(items is IList) ||
                !result.TryGetValue("total_pages",out pages) || !Int32.TryParse(Convert.ToString(pages),out pageCount))
                throw new InvalidDataException("读取的任务记录不完整，请稍后重新核对。");
            foreach(Dictionary<string,object> note in (IList)items)notes.Add(note);
            if(((IList)items).Count==0 || pageIndex>=pageCount)break;
        }
        return notes;
    }
    static string DayOf(Dictionary<string,object> note) {
        var match = Regex.Match((string)note["comment"], @"<h3[^>]*>每日进展\s*[·:：]\s*(\d{4}-\d{2}-\d{2})</h3>");
        return match.Success ? match.Groups[1].Value : "";
    }
    static List<long> MergedIds(string html) {
        var match = Regex.Match(html, "data-tasktrace-merged=\"([0-9,]*)\"");
        var result = new List<long>(); long id;
        foreach(string value in match.Groups[1].Value.Split(',')) if(long.TryParse(value,out id) && id>0) result.Add(id);
        return result;
    }
    // Match the browser and service when devices use different offsets or sub-millisecond precision.
    static long ProgressCreated(Dictionary<string,object> note) {
        object value;DateTimeOffset stamp;
        if(!note.TryGetValue("created",out value))return 0;
        // .NET rounds sub-tick fractions up, whereas UnixMilli and JS truncate.
        string created=Regex.Replace(Convert.ToString(value),@"(\.\d{3})\d+","$1");
        return DateTimeOffset.TryParse(created,System.Globalization.CultureInfo.InvariantCulture,System.Globalization.DateTimeStyles.AssumeUniversal,out stamp)?stamp.UtcDateTime.Ticks/TimeSpan.TicksPerMillisecond:0;
    }
    static string ProgressAuthor(Dictionary<string,object> note) {
        return ProgressAuthor(note,ReadFloatingTeamMarker(Convert.ToString(note["comment"])));
    }
    static string ProgressAuthor(Dictionary<string,object> note,FloatingTeamMarker marker) {
        string author=marker==null?"":marker.author;
        object raw;var user=note.TryGetValue("author",out raw)?raw as Dictionary<string,object>:null;
        if(String.IsNullOrWhiteSpace(author) && user!=null) {object name;if(user.TryGetValue("username",out name))author=Convert.ToString(name);else if(user.TryGetValue("name",out name))author=Convert.ToString(name);}
        return author??"";
    }
    static ILookup<bool,Dictionary<string,object>> ProgressByAuthor(List<Dictionary<string,object>> daily,string day) {
        string local=TeamIdentityName(Environment.UserName);
        return daily.Where(note=>DayOf(note)==day).Reverse().ToLookup(note=>{
            // Legacy progress may have no team marker. Never use a different
            // author's record as the precondition for this user's next save.
            string author=TeamIdentityName(ProgressAuthor(note));
            return author=="" || String.Equals(author,local,StringComparison.OrdinalIgnoreCase);
        });
    }
    static List<DateTime> ProgressDates(List<Dictionary<string,object>> notes) {
        return VisibleProgressDates(DailyHistory(notes));
    }
    static List<DateTime> VisibleProgressDates(List<Dictionary<string,object>> daily) {
        var dates=new List<DateTime>();DateTime date;
        foreach(string value in daily.Select(note=>DayOf(note)).Distinct())if(DateTime.TryParseExact(value,"yyyy-MM-dd",System.Globalization.CultureInfo.InvariantCulture,System.Globalization.DateTimeStyles.None,out date))dates.Add(date.Date);
        return dates;
    }
    static string ProgressBody(string html,long taskId=0) {
        return ProgressDisplayBody(SplitProgressReferences(html,taskId).Body);
    }
    SharedList ReadShared(List<Dictionary<string,object>> notes) {
        var list = new SharedList();
        var record = notes.OrderByDescending(note => Convert.ToInt64(note["id"])).FirstOrDefault(note => IsSharedComment(Convert.ToString(note["comment"])));
        if(record != null) {
            list.CommentId = Convert.ToInt64(record["id"]);
            var reservedIds=new HashSet<string>(StringComparer.Ordinal);
            foreach(var match in SharedItemMarkups((string)record["comment"])) {
                string tag="<li "+match.Attrs+">";
                string id=OutstandingAttribute(tag,"data-id");
                if(String.IsNullOrEmpty(id) || !reservedIds.Add(id))id=null;
                int value=7,parsed;
                if(Int32.TryParse(OutstandingAttribute(tag,"data-priority"),out parsed))value=parsed;
                list.Items.Add(ReadSharedItem(id,value,tag,match.Body));
            }
            // Reserve named rows before assigning the same fallback IDs as the sync service.
            for(int index=0;index<list.Items.Count;index++) {
                if(list.Items[index].Id!=null)continue;
                string prefix="item-"+index,id=prefix;
                for(int suffix=1;!reservedIds.Add(id);suffix++)id=prefix+"-"+suffix;
                list.Items[index].Id=id;
            }
        } else {
            var latest = DailyHistory(notes).FirstOrDefault();
            if(latest != null) {
                var match = Regex.Match((string)latest["comment"], @"<p>\s*<strong>遗留问题 / 下一步</strong>\s*</p>\s*<p>(.*?)</p>", RegexOptions.Singleline);
                int index=0;
                foreach(string value in Regex.Split(match.Groups[1].Value, @"<br\s*/?>")) if(value.Trim()!="") list.Items.Add(new PendingItem {Id="legacy-"+latest["id"]+"-"+(index++),Html=value,Priority=defaultPriority});
            }
        }
        list.OriginalItems=list.Items.Select(item=>item.Copy()).ToList();return list;
    }
    static string CommentDigest(string html) {
        using(var hash=System.Security.Cryptography.SHA256.Create()) {
            return BitConverter.ToString(hash.ComputeHash(Encoding.UTF8.GetBytes(html))).Replace("-","").ToLowerInvariant();
        }
    }
    static bool UncertainOutstandingResponse(Exception error) {
        var api=error as FloatingApiException;
        if(api!=null)return !api.SessionRenewal && api.Code!=5033 && api.Code!=4036 &&
            (api.Status==408 || api.Status==500 || api.Status==502 || api.Status==503 || api.Status==504);
        return error is HttpRequestException || error is TimeoutException || error is IOException || error is InvalidDataException;
    }
    async Task<List<Dictionary<string,object>>> OutstandingHistory(long id) {
        try {return await ReadHistory(id);}
        catch(Exception error) {
            if(!UncertainOutstandingResponse(error) || SaveCancellation.IsCancellationRequested)throw;
        }
        // A failed verification read does not consume another write attempt.
        await Task.Delay(120,SaveCancellation);
        return await ReadHistory(id);
    }
    async Task WriteShared(long id, SharedList list,Action<List<PendingItem>> onSubmit=null) {
        var gate=RetainOutstandingWriteLock(id);
        bool acquired=false;
        try {
            acquired=await gate.Semaphore.WaitAsync(TimeSpan.FromSeconds(15),SaveCancellation);
            if(!acquired)throw new TimeoutException("这项任务的遗留事项正在其他窗口保存，请稍后重试。");
            var original=list.OriginalItems??new List<PendingItem>();
            SharedList before=null;
            List<PendingItem> submitted=null;
            Exception uncertain=null;
            for(int attempt=0;;attempt++) {
                var notes=await OutstandingHistory(id);
                var latest=ReadShared(notes);
                // Even the last write can commit and lose its reply. The final
                // iteration is read-only and never replaces a concurrent edit.
                bool confirmed=uncertain!=null && OutstandingWriteConfirmed(before,submitted,latest);
                if(uncertain!=null && !confirmed && (attempt>=2 || uncertain is TimeoutException)) {
                    // The service can finish after our first read, particularly
                    // when a network share was slow. Never replay a timed-out POST.
                    await Task.Delay(300,SaveCancellation);
                    notes=await OutstandingHistory(id);
                    latest=ReadShared(notes);
                    confirmed=OutstandingWriteConfirmed(before,submitted,latest);
                    if(!confirmed)System.Runtime.ExceptionServices.ExceptionDispatchInfo.Capture(uncertain).Throw();
                }
                var merged=confirmed?latest.Items:MergeOutstandingEdits(original,list.Items,latest.Items);
                long commentId=latest.CommentId;
                if(confirmed || (commentId>0 && SameOutstandingList(merged,latest.Items))) {
                    if(attempt>0 && undoRecording)await RefreshUndo();
                } else {
                    string path="/tasks/"+id+"/comments"+(commentId==0?"":"/"+commentId);
                    // Guard the exact API text, before HTML normalization.
                    string version=commentId==0?null:CommentDigest((string)notes.First(note=>Convert.ToInt64(note["id"])==commentId)["comment"]);
                    if(onSubmit!=null)onSubmit(merged);
                    bool retry=false;
                    try {
                        var saved=await Api(commentId==0?"POST":"PUT",path,new {comment=OutstandingListHtml(merged)},commentVersion:version);
                        object raw;long savedId;
                        if(saved==null || !saved.TryGetValue("id",out raw) || !Int64.TryParse(Convert.ToString(raw),out savedId) ||
                            savedId<=0 || (commentId>0 && savedId!=commentId))
                            throw new InvalidDataException("本机服务未返回正确的遗留事项清单编号，保存结果待核对。");
                        commentId=savedId;
                    } catch(Exception error) {
                        if(SaveCancellation.IsCancellationRequested)throw;
                        var api=error as FloatingApiException;
                        bool stale=api!=null && !api.SessionRenewal && (api.Status==404 || (api.Status==409 && api.Code==4097));
                        if(stale) {
                            // The first write can land just before its retry and
                            // invalidate that retry's version. Verify the first
                            // payload rather than remembering the rejected one.
                            if(attempt>0 && uncertain==null)throw;
                        } else if(UncertainOutstandingResponse(error)) {
                            before=latest;
                            submitted=merged;
                            uncertain=error;
                        } else throw;
                        retry=true;
                    }
                    if(retry){await Task.Delay(120,SaveCancellation);continue;}
                }
                list.Items=merged;
                list.CommentId=commentId;
                list.OriginalItems=merged.Select(item=>item.Copy()).ToList();
                return;
            }
        } finally {ReleaseOutstandingWriteLock(id,gate,acquired);}
    }
    static string OutstandingListHtml(IEnumerable<PendingItem> items) {
        var html=new StringBuilder("<h3 "+SharedTypeMarker+">"+SharedHeading+"</h3><ul>");
        foreach(var item in items) {
            html.Append("<li data-id=\"").Append(WebUtility.HtmlEncode(item.Id))
                .Append("\" data-done=\"").Append(item.Done?"true":"false")
                .Append("\" data-priority=\"").Append(Math.Max(0,Math.Min(9,item.Priority)))
                .Append("\" data-progress=\"").Append(ManualCompletion(item.Completion)).Append('"');
            AppendOutstandingAttribute(html,"data-completed-at",item.CompletedAt);
            AppendOutstandingAttribute(html,"data-reminder",item.ReminderAt);
            AppendOutstandingAttribute(html,"data-reminder-repeat",item.RepeatRule);
            html.Append('>').Append(item.Html);
            if(!String.IsNullOrWhiteSpace(item.NoteHtml))
                html.Append("<aside data-tasktrace-outstanding-note=\"true\" hidden>").Append(item.NoteHtml).Append("</aside>");
            html.Append("</li>");
        }
        return html.Append("</ul>").ToString();
    }
    static void AppendOutstandingAttribute(StringBuilder html,string attribute,string value) {
        if(!String.IsNullOrWhiteSpace(value))html.Append(' ').Append(attribute).Append("=\"").Append(WebUtility.HtmlEncode(value)).Append('"');
    }
    TableLayoutPanel TextFieldRow(TextBox input, string description, Control action) {
        var row = new TableLayoutPanel { Dock = DockStyle.Fill, ColumnCount = 2, RowCount = 2 };
        row.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100)); row.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, action.Width>0?action.Width:68));
        row.RowStyles.Add(new RowStyle(SizeType.Absolute, 20));row.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
        var label=new Label {Text=description,Dock=DockStyle.Fill,TextAlign=ContentAlignment.BottomLeft,AutoEllipsis=true,AccessibleName=description};
        input.AccessibleDescription=description;
        row.Controls.Add(label,0,0);row.SetColumnSpan(label,2);row.Controls.Add(input,0,1);row.Controls.Add(action,1,1);
        return row;
    }
    TableLayoutPanel Row(TextBox input, string description, string title, EventHandler action) {
        bool primary=title=="新增" || title=="添加事项";
        var button = new Button { Text = title, Dock = DockStyle.Fill, BackColor = primary ? Blue : SystemColors.Control, ForeColor = primary ? Color.White : ForeColor, FlatStyle = FlatStyle.Flat };
        button.Click += action;return TextFieldRow(input,description,button);
    }
    static string PriorityChoiceText(int value) { return value + (value == 0 ? " · 最高" : value == 9 ? " · 最低" : ""); }
    static int ApiPriority(int value) { return 10-Math.Max(0,Math.Min(9,value)); }
    void InitializePriorityChoice(ComboBox choice,int selected) {
        choice.Items.Clear();for(int value=0;value<=9;value++)choice.Items.Add(PriorityChoiceText(value));
        choice.SelectedIndex=Math.Max(0,Math.Min(9,selected));
    }
    TableLayoutPanel TaskCreationRow(TextBox input,ComboBox priority,string description,string title,EventHandler action) {
        var button=new Button {Text=title,Dock=DockStyle.Fill,BackColor=Blue,ForeColor=Color.White,FlatStyle=FlatStyle.Flat};button.Click+=action;
        return TaskCreationRow(input,priority,description,button);
    }
    TableLayoutPanel TaskCreationRow(TextBox input,ComboBox priority,string description,Control action) {
        var row=new TableLayoutPanel {Dock=DockStyle.Fill,ColumnCount=3,RowCount=2};
        row.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,100));row.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,82));row.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,96));
        row.RowStyles.Add(new RowStyle(SizeType.Absolute,20));row.RowStyles.Add(new RowStyle(SizeType.Percent,100));
        var inputLabel=new Label {Text=description,Dock=DockStyle.Fill,TextAlign=ContentAlignment.BottomLeft,AutoEllipsis=true,AccessibleName=description};
        var priorityLabel=new Label {Text="优先级",Dock=DockStyle.Fill,TextAlign=ContentAlignment.BottomLeft,AccessibleName="优先级说明"};
        action.Dock=DockStyle.Fill;
        input.AccessibleDescription=description;priority.AccessibleDescription="0 最高，9 最低";
        row.Controls.Add(inputLabel,0,0);row.Controls.Add(priorityLabel,1,0);row.Controls.Add(input,0,1);row.Controls.Add(priority,1,1);row.Controls.Add(action,2,1);
        return row;
    }
    void ShowNewTaskEditor() {
        if(simpleMode || closing || IsDisposed)return;
        if(collapsed)ToggleFold();
        newTaskEntryGeneration++;
        addRow.Visible=true;content.RowStyles[1].Height=70;RefreshFullLayout();
        if(IsHandleCreated)FloatingUi.Post(this,new Action(delegate {if(!closing && addRow.Visible)entry.Focus();}));
    }
    void HideNewTaskEditor() {
        if(addRow==null)return;
        newTaskEntryGeneration++;
        DisposeNewTaskEntryDismissal();
        entry.Clear();entryPriority.SelectedIndex=defaultPriority;addRow.Visible=false;content.RowStyles[1].Height=0;RefreshFullLayout();
    }
    async Task ChangeTaskTreeLayout() {
        var selection=tasks.SelectedNode;
        if(!taskSurface.IsSelected(selection))selection=null;
        ApplyTaskTreeLayout();
        RefreshDisplayStatusMenu();
        if(!rendering){SaveBounds();await Reload(selection);}
    }
    void ApplyTaskTreeLayout() {
        bool flat=singleLine.Checked;
        tasks.SingleLinePaths=flat;
        tasks.SetWrappedText(!flat);
        tasks.ShowLines=!flat;
        tasks.ShowRootLines=true;
        tasks.ShowPlusMinus=!flat;
        tasks.Indent=flat?0:20;
        if(flat)tasks.ExpandAll();
        tasks.SyncCompletionStates();
        tasks.Invalidate();taskSurface.Rebuild(true);
    }
    void QueueFullLayoutRefresh() {
        if(simpleMode || closing || IsDisposed || fullLayoutRefreshQueued || !IsHandleCreated || WindowState!=FormWindowState.Normal)return;
        fullLayoutRefreshQueued=true;
        FloatingUi.Post(this,new Action(delegate {fullLayoutRefreshQueued=false;RefreshFullLayout();}));
    }
    void RefreshFullLayout() {
        if(simpleMode || closing || IsDisposed || toolbar==null || content==null || WindowState!=FormWindowState.Normal)return;
        toolbar.PerformLayout();content.PerformLayout();
        if(addRow!=null && addRow.Visible)addRow.PerformLayout();
        if(searchRow!=null)searchRow.PerformLayout();
        content.Invalidate(true);
    }
    void TestResponsiveFullLayout() {
        var original=ClientSize;bool editorWasVisible=addRow.Visible;
        try {
            int narrowWidth=Math.Max(334,MinimumSize.Width-16),wideWidth=Math.Max(640,original.Width),height=Math.Max(404,original.Height);
            ShowNewTaskEditor();
            ClientSize=new Size(narrowWidth,height);RefreshFullLayout();
            int narrowEntry=entry.Width,narrowSearch=search.Width,narrowProject=projects.Width;
            using(var bitmap=new Bitmap(Width,Height)){DrawToBitmap(bitmap,new Rectangle(Point.Empty,Size));bitmap.Save(Path.Combine(data,"floating-new-task-compact-test.png"));}
            ClientSize=new Size(wideWidth,height);RefreshFullLayout();
            if(entry.Width<=narrowEntry || search.Width<=narrowSearch || projects.Width<=narrowProject)throw new Exception("Floating fields did not expand after widening the window");
            using(var bitmap=new Bitmap(Width,Height)){DrawToBitmap(bitmap,new Rectangle(Point.Empty,Size));bitmap.Save(Path.Combine(data,"floating-new-task-wide-test.png"));}
            ClientSize=new Size(narrowWidth,height);RefreshFullLayout();
            if(Math.Abs(entry.Width-narrowEntry)>2 || Math.Abs(search.Width-narrowSearch)>2 || Math.Abs(projects.Width-narrowProject)>2)throw new Exception("Floating fields did not shrink back after widening the window");
            HideNewTaskEditor();RefreshFullLayout();
            int verticalGap=searchRow.Top-projectRow.Bottom;bottomActions.PerformLayout();
            if(verticalGap>8 || projectRow.Height>34 || content.GetColumnWidths()[0]>content.ClientSize.Width-content.Padding.Horizontal+2)throw new Exception("Project and search layout retained excess space after resizing");
            if(bottomActions.Controls.Cast<Control>().Any(action=>!action.Visible || action.Top!=3 || action.Right+action.Margin.Right>bottomActions.ClientSize.Width))throw new Exception("Bottom actions wrapped or were clipped at the minimum window width");
            using(var bitmap=new Bitmap(Width,Height)){DrawToBitmap(bitmap,new Rectangle(Point.Empty,Size));bitmap.Save(Path.Combine(data,"floating-full-resize-return-test.png"));}
            ClientSize=new Size(wideWidth,height);RefreshFullLayout();
            ClientSize=new Size(narrowWidth,height);RefreshFullLayout();
            if(Math.Abs(search.Width-narrowSearch)>2 || Math.Abs(projects.Width-narrowProject)>2)throw new Exception("Repeated wide-to-narrow resizing left stale field widths");
        } finally {
            ClientSize=original;
            if(editorWasVisible)ShowNewTaskEditor();else HideNewTaskEditor();
            RefreshFullLayout();
        }
    }
    Dictionary<string, object> ReadObject(string value) { return json.Deserialize<Dictionary<string, object>>(value); }
    async Task<Dictionary<string, object>> Api(string method, string path, object body, bool retry = true, string idempotencyKey = null, string commentVersion = null, bool confirmShare = false) {
        using(var request = new HttpRequestMessage(new HttpMethod(method), url + "/api/v2" + path)) {
            string requestToken = token;
            request.Headers.Authorization = new System.Net.Http.Headers.AuthenticationHeaderValue("Bearer", requestToken);
            if(idempotencyKey!=null)request.Headers.Add("Idempotency-Key",idempotencyKey);
            if(commentVersion!=null)request.Headers.Add("X-TaskTrace-Comment-SHA256",commentVersion);
            if(confirmShare)request.Headers.Add("X-TaskTrace-Confirm-Share","true");
            bool teamSync=path=="/tasktrace/team/sync" || path.StartsWith("/tasktrace/team/sync?",StringComparison.Ordinal);
            bool recordUndo = undoRecording && method != "GET" && path != "/tasktrace/undo" && !teamSync && !path.StartsWith("/tasktrace/exports/", StringComparison.Ordinal) && !path.StartsWith("/oauth/", StringComparison.Ordinal);
            if(recordUndo) { request.Headers.Add("X-TaskTrace-Undo", "1"); if(undoGroup.Value!=null)request.Headers.Add("X-TaskTrace-Undo-Group",undoGroup.Value); }
            if(body != null) request.Content = new StringContent(json.Serialize(body), Encoding.UTF8, method == "PATCH" ? (body is object[] ? "application/json-patch+json" : "application/merge-patch+json") : "application/json");
            using(var response = await SendLocalRequest(path == "/tasktrace/exports/markdown" ? markdownExportHttp : teamSync ? teamSyncHttp : http,request,path == "/tasktrace/exports/markdown" ? (TimeSpan?)TimeSpan.FromMinutes(10) : teamSync ? TimeSpan.FromSeconds(90) : (TimeSpan?)null)) {
                if(response.StatusCode == HttpStatusCode.Unauthorized && retry) {
                    await RefreshDesktopSession(requestToken);
                    if(DropClosing && path.EndsWith("/outstanding/move",StringComparison.Ordinal))throw new OperationCanceledException();
                    return await Api(method, path, body, false, idempotencyKey, commentVersion, confirmShare);
                }
                string responseBody = await response.Content.ReadAsStringAsync();
                if(!response.IsSuccessStatusCode) {
                    string message = response.StatusCode == HttpStatusCode.Forbidden
                        ? "当前不具备写权限，修改已保留。所属人开放写权限后无需关闭窗口，直接重试保存即可。"
                        : "操作未保存（" + (int)response.StatusCode + "），请刷新后重试。";
                    int errorCode;
                    message=ApiFailureMessage(response.StatusCode,path,responseBody,message,out errorCode);
                    if(response.StatusCode==HttpStatusCode.Conflict) {
                        if(errorCode==4097)message="遗留事项清单正在其他窗口更新，当前输入已保留，请稍后重试。";
                        if(errorCode==4098)message="此进展已存在其他版本，当前输入已保留，请核对历史进展后再保存。";
                    }
                    throw new FloatingApiException((int)response.StatusCode,method,path,message,code:errorCode);
                }
                Dictionary<string,object> result;
                try {result=ReadObject(responseBody);}
                catch(ArgumentException error){throw new InvalidDataException("本机服务返回的数据不完整。",error);}
                catch(InvalidOperationException error){throw new InvalidDataException("本机服务返回的数据格式不正确。",error);}
                if(recordUndo) await RefreshUndo();
                return result;
            }
        }
    }
    async Task RefreshDesktopSession(string rejectedAccessToken) {
        await refreshGate.WaitAsync(SaveCancellation);
        try {
            if(token != rejectedAccessToken) return;
            const string path = "/oauth/token";
            using(var request = new HttpRequestMessage(HttpMethod.Post, url + "/api/v2" + path)) {
                request.Content = new StringContent(json.Serialize(new { grant_type = "refresh_token", refresh_token = refresh }), Encoding.UTF8, "application/json");
                using(var response = await SendLocalRequest(http, request)) {
                    if(!response.IsSuccessStatusCode) {
                        string message = response.StatusCode == HttpStatusCode.Unauthorized
                            ? "悬浮窗登录已过期，请退出并重新启动 TaskTrace。"
                            : "续期悬浮窗登录失败（HTTP " + (int)response.StatusCode + "）。";
                        throw new FloatingApiException((int)response.StatusCode, "POST", path, message, sessionRenewal: true);
                    }
                    var pair = ReadObject(await response.Content.ReadAsStringAsync());
                    string access = BrowserField(pair, "access_token"), renewal = BrowserField(pair, "refresh_token");
                    if(String.IsNullOrWhiteSpace(access) || access.Split('.').Length != 3 || String.IsNullOrWhiteSpace(renewal))
                        throw new InvalidOperationException("本机服务返回的悬浮窗登录续期信息不完整。");
                    token = access;
                    refresh = renewal;
                }
            }
        } finally { refreshGate.Release(); }
    }
    string ApiFailureMessage(HttpStatusCode code,string path,string body,string fallback,out int errorCode) {
        errorCode=0;
        try {
            var problem=ReadObject(body);object value;
            if(problem.TryGetValue("code",out value))Int32.TryParse(Convert.ToString(value),out errorCode);
            if(code==HttpStatusCode.Conflict && path.StartsWith("/projects/",StringComparison.Ordinal) && path.EndsWith("/tasks",StringComparison.Ordinal)
                && errorCode==4090)return TaskDepthMessage;
            string summary=problem.TryGetValue("detail",out value)||problem.TryGetValue("message",out value)?Convert.ToString(value):"";
            var details=new List<string>();
            if(problem.TryGetValue("errors",out value)&&value is IEnumerable)foreach(object entry in (IEnumerable)value){var error=entry as Dictionary<string,object>;object reason;if(error!=null&&error.TryGetValue("message",out reason)&&!String.IsNullOrWhiteSpace(Convert.ToString(reason)))details.Add(Convert.ToString(reason));}
            if(code==HttpStatusCode.Forbidden && (String.IsNullOrWhiteSpace(summary)||String.Equals(summary,"forbidden",StringComparison.OrdinalIgnoreCase)))summary="";
            string message=String.IsNullOrWhiteSpace(summary)?fallback:summary;
            foreach(string detail in details.Distinct())if(!message.Contains(detail))message+="；"+detail;
            return message;
        }catch{return fallback;}
    }
    static string TeamIdentityName(string value) {
        value=(value??"").Trim();int slash=value.LastIndexOf('\\');if(slash>=0)value=value.Substring(slash+1);int at=value.IndexOf('@');if(at>0)value=value.Substring(0,at);return value;
    }
    async Task<bool?> RefreshTeamWritePermission(long taskId,Action<bool> reportShared) {
        try {
        var state=await Api("GET","/tasktrace/team",null);
        object enabledValue;if(state.TryGetValue("enabled",out enabledValue)&&!Convert.ToBoolean(enabledValue)){if(reportShared!=null)reportShared(false);return true;}
        string username=TeamIdentityName(state.ContainsKey("username")?Convert.ToString(state["username"]):Environment.UserName);
        object bindingValues;if(!state.TryGetValue("bindings",out bindingValues) || !(bindingValues is IEnumerable)){if(reportShared!=null)reportShared(false);return true;}
        foreach(object rawBinding in (IEnumerable)bindingValues) {
            var binding=rawBinding as Dictionary<string,object>;if(binding==null)continue;
            bool match=binding.ContainsKey("root_task_id")&&Convert.ToInt64(binding["root_task_id"])==taskId;
            object ids;if(!match&&binding.TryGetValue("task_ids",out ids))foreach(object id in (IEnumerable)ids)if(Convert.ToInt64(id)==taskId){match=true;break;}
            if(!match)continue;
            if(reportShared!=null)reportShared(true);
            object targets;if(binding.TryGetValue("permission_targets",out targets))foreach(object rawTarget in (IEnumerable)targets) {
                var target=rawTarget as Dictionary<string,object>;if(target==null||!target.ContainsKey("task_id")||Convert.ToInt64(target["task_id"])!=taskId)continue;
                object permissions;if(!target.TryGetValue("permissions",out permissions))break;
                foreach(object rawPermission in (IEnumerable)permissions) {
                    var permission=rawPermission as Dictionary<string,object>;if(permission==null)continue;
                    if(!String.Equals(TeamIdentityName(Convert.ToString(permission["username"])),username,StringComparison.OrdinalIgnoreCase))continue;
                    object write;return permission.TryGetValue("write",out write)&&Convert.ToBoolean(write);
                }
            }
            return binding.ContainsKey("owner")&&String.Equals(TeamIdentityName(Convert.ToString(binding["owner"])),username,StringComparison.OrdinalIgnoreCase);
        }
        if(reportShared!=null)reportShared(false);
        return true;
        } catch { return null; }
    }
    void WarnIfTeamReadOnly(long taskId, Form dialog, Label feedback,Action<bool> reportShared=null) {
        RefreshTeamWritePermission(taskId,reportShared).ContinueWith(check => {
            if(check.Status != TaskStatus.RanToCompletion || check.Result!=false || dialog.IsDisposed) return;
            try { FloatingUi.Post(dialog,(Action)delegate {
                if(dialog.IsDisposed) return;
                feedback.Text="当前协作权限为只读。你可以编辑并保留草稿；所属人开放写权限后无需关闭窗口，直接重试保存即可。";
                MessageBox.Show(dialog,feedback.Text,"TaskTrace · 只读协作任务",MessageBoxButtons.OK,MessageBoxIcon.Information);
            }); } catch { }
        });
    }
    void SetBusy(bool value) { busy = value; if(!closing) { content.Enabled = !value; tasks.Enabled = !value; taskSurface.Enabled=!value; toolbar.Enabled = !value; UpdateUndoControls(); UpdateSimpleModeState(); SyncCaptionSettings(); } }
    async Task Reload(TreeNode revealSelection=null) {
        if(busy || closing) return; SetBusy(true);
        try { status.ForeColor = ForeColor; SetTaskSummary("正在同步…"); await LoadTasks(revealSelection:revealSelection); await RefreshUndo(); }
        catch(Exception e) { Error(e); }
        finally { SetBusy(false); }
    }
    void LoadTreePreferences() {
        try { var values = json.Deserialize<long[]>(File.ReadAllText(Path.Combine(data, "floating-tree.json"))); foreach(long id in values) collapsedTasks.Add(id); } catch { }
    }
    void SaveTreePreferences() {
        try { File.WriteAllText(Path.Combine(data, "floating-tree.json"), json.Serialize(new List<long>(collapsedTasks))); } catch { }
    }

    async Task AddTask() {
        if(busy || closing || string.IsNullOrWhiteSpace(entry.Text)) return;
        var project = projects.SelectedItem as Project; if(project == null) return;
        bool created=false;SetBusy(true);
        try { await Api("POST", "/projects/" + project.Id + "/tasks", new { title = entry.Text.Trim(), priority = ApiPriority(entryPriority.SelectedIndex) }); search.Clear(); page = 1; await LoadTasks(); HideNewTaskEditor(); created=true; }
        catch(Exception e) { Error(e); } finally { SetBusy(false); if(addRow.Visible)entry.Focus();else if(created)taskSurface.Focus(); }
    }
    sealed class PastedImage {
        public byte[] Bytes;
        public long Id;
        // The upload may commit before a timeout. Keep its replay identity
        // with the draft even when the server attachment ID is still unknown.
        public Guid UploadId=Guid.NewGuid();
        internal string UploadName(){return "tasktrace-progress-"+UploadId.ToString("N")+".png";}
    }
    const string LocalProgressMarkerPrefix = "local-progress-";
    async Task<long> SaveProgressComment(long taskId,long commentId,string note,bool replayable=false,string version=null,PendingProgressWrite write=null) {
        string method=commentId==0?"POST":"PUT",path="/tasks/"+taskId+"/comments"+(commentId==0?"":"/"+commentId);
        if(write!=null)write.Comment=note;
        for(int attempt=0;;attempt++) {
            Exception unconfirmed=null;
            try {
                var saved=await Api(method,path,new{comment=note},commentVersion:version);
                object value;long id;
                if(saved==null || !saved.TryGetValue("id",out value) || !Int64.TryParse(Convert.ToString(value),out id) || id<=0)
                    throw new HttpRequestException("本机服务没有返回进展编号，无法确认是否保存成功。");
                if(write!=null) {
                    write.Stored=saved.TryGetValue("comment",out value)?value as string:null;
                    write.Retried=attempt>0;
                }
                return id;
            } catch(Exception error) {
                var apiError=error as FloatingApiException;
                bool transient=apiError!=null && !apiError.SessionRenewal && apiError.Code!=5033 &&
                    (apiError.Status==503 || (replayable && (apiError.Status==500 || apiError.Status==502 || apiError.Status==504)));
                if(commentId>0 && version!=null && !SaveCancellation.IsCancellationRequested &&
                    (error is HttpRequestException || error is TimeoutException || (apiError!=null && apiError.Code==4098)))
                    unconfirmed=error;
                else if(attempt>0 || SaveCancellation.IsCancellationRequested ||
                    (!transient && !(replayable && (error is HttpRequestException || error is TimeoutException))))throw;
            }
            // A lost PUT response may be followed by a version mismatch. Confirm
            // the exact body before calling it saved, never overwrite the newer row.
            if(unconfirmed!=null) {
                try {
                    var latest=await ReadHistory(taskId);
                    var stored=latest.FirstOrDefault(row=>Convert.ToInt64(row["id"])==commentId);
                    if(stored!=null && Convert.ToString(stored["comment"])==note) {
                        if(write!=null){write.Stored=note;write.Retried=true;write.History=latest;}
                        return commentId;
                    }
                } catch(Exception){ /* Keep the actual write error. */ }
                System.Runtime.ExceptionServices.ExceptionDispatchInfo.Capture(unconfirmed).Throw();
            }
            // A busy response did not write. Marked POSTs can also recover a lost reply.
            await Task.Delay(180,SaveCancellation);
        }
    }
    async Task<long> SaveProgress(long id, DateTime day, string progress, string nextStep, List<PastedImage> pictures = null, long commentId = 0, string bodyOverride = null, List<long> mergedIds = null, List<ProgressReference> references = null, string marker = null, string version = null, PendingProgressWrite write = null) {
        if(references==null && commentId>0) {
            var existing=(await ReadHistory(id)).FirstOrDefault(row=>Convert.ToInt64(row["id"])==commentId);
            if(existing!=null)references=SplitProgressReferences((string)existing["comment"],id).References;
        }
        string note = "<h3>每日进展 · " + day.ToString("yyyy-MM-dd") + "</h3><p>" + WebUtility.HtmlEncode(progress.Trim()).Replace("\r\n", "<br>").Replace("\n", "<br>") + "</p>";
        if(bodyOverride != null) note = "<h3 data-tasktrace-merged=\"" + String.Join(",", mergedIds ?? new List<long>()) + "\">每日进展 · " + day.ToString("yyyy-MM-dd") + "</h3>" + bodyOverride;
        if(!string.IsNullOrWhiteSpace(nextStep)) note += "<p><strong>遗留问题 / 下一步</strong></p><p>" + WebUtility.HtmlEncode(nextStep.Trim()).Replace("\r\n", "<br>").Replace("\n", "<br>") + "</p>";
        if(pictures != null) foreach(var picture in pictures) {
            if(picture.Id == 0)
                picture.Id=await UploadEditorFile(id,picture.Bytes,picture.UploadName(),"image/png");
            note += "<p><img src=\"/api/v1/tasks/" + id + "/attachments/" + picture.Id + "\" alt=\"进展图片\"></p>";
        }
        note += SerializeProgressReferences(references);
        if(!String.IsNullOrWhiteSpace(marker))note+=FloatingTeamMarkerHtml(marker,Environment.UserName);
        return await SaveProgressComment(id,commentId,note,commentId==0 && !String.IsNullOrWhiteSpace(marker),version,write);
    }
    sealed class PendingProgressWrite {
        public string Signature,Body,TeamId,Comment,Stored;
        public bool Retried;
        public List<Dictionary<string,object>> History;

        // The editor strips metadata and legacy next steps. Compare the complete
        // request instead. Only the first shared entry gains an empty-day parent.
        bool Matches(string html) {
            return html==Comment || (!TeamId.StartsWith(LocalProgressMarkerPrefix,StringComparison.Ordinal) &&
                Comment.StartsWith("<h3>",StringComparison.Ordinal) &&
                html=="<h3 data-tasktrace-team-merged=\""+EmptyProgressDay+"\">"+Comment.Substring(4));
        }
        public Dictionary<string,object> Receipt(List<Dictionary<string,object>> daily,string day) {
            var current=ProgressByAuthor(daily,day)[true].ToList();
            return current.Count==1 && !(current[0] is ConcurrentProgress) && Matches((string)current[0]["comment"])
                ?current[0]:null;
        }
    }
    sealed class ProgressDraft { public string Text, Html, BaseVersion, BranchVersion; public List<PastedImage> Pictures; public List<ProgressReference> References; }
    async void ShowProgress() {
        if(busy || closing) return;
        long id=SelectedTaskId();
        if(id<=0) { status.Text="请先选中任务或遗留事项。";return; }
        await EditProgress(id,TaskTitle(id));
    }
    async Task EditProgress(long id,string taskTitle,bool verify=false,bool expectSavedImage=false) {
        if(closing)return;var editorEntry=editorWindows.Open("progress:"+id);if(editorEntry==null)return;
        try {
            var task=await Api("GET","/tasks/"+id,null);
            taskTitle=Convert.ToString(task["title"]);
            var history = await ReadHistory(id);
            using(var dialog=DpiDialog(new Form {Text="每日进展 · "+taskTitle,Size=new Size(620,860),MinimumSize=new Size(460,700),Font=Font,Icon=this.Icon,TopMost=TopMost,StartPosition=FormStartPosition.CenterParent,ShowInTaskbar=true,MinimizeBox=true})) {
                var layout=new TableLayoutPanel {Dock=DockStyle.Fill,Padding=new Padding(14),ColumnCount=1,RowCount=9};
                layout.RowStyles.Add(new RowStyle(SizeType.Absolute,42));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,32));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,40));layout.RowStyles.Add(new RowStyle(SizeType.Percent,100));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,0));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,82));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,36));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,36));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,52));
                var descriptionPanel=new TableLayoutPanel {Dock=DockStyle.Fill,ColumnCount=1,RowCount=3,Margin=new Padding(0)};
                descriptionPanel.RowStyles.Add(new RowStyle(SizeType.Absolute,38));descriptionPanel.RowStyles.Add(new RowStyle(SizeType.Percent,100));descriptionPanel.RowStyles.Add(new RowStyle(SizeType.Absolute,0));
                var descriptionToggle=new Button {Text="查看/编辑任务描述",Dock=DockStyle.Fill,AccessibleName="展开或收起任务描述编辑区"};
                bool taskCanInherit=taskParents.ContainsKey(id);var taskAppearance=AppearancePicker(taskCanInherit);taskAppearance.Width=138;SelectAppearance(taskAppearance,LocalTaskAppearance(id));
                var descriptionHeader=new TableLayoutPanel{Dock=DockStyle.Fill,ColumnCount=3,RowCount=1,Margin=Padding.Empty};descriptionHeader.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,100));descriptionHeader.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,112));descriptionHeader.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,140));
                descriptionHeader.Controls.Add(descriptionToggle,0,0);descriptionHeader.Controls.Add(new Label{Text="背景色（仅本机）",Dock=DockStyle.Fill,TextAlign=ContentAlignment.MiddleRight,AccessibleName="任务背景色说明"},1,0);descriptionHeader.Controls.Add(taskAppearance,2,0);
                var descriptionEditor=new ProgressHtmlEditor {Dock=DockStyle.Fill,Visible=false,AccessibleName="任务描述，支持粘贴图片，双击图片查看大图"};
                var descriptionActions=new FlowLayoutPanel {Dock=DockStyle.Fill,Visible=false,WrapContents=false};
                var saveDescription=new Button {Text="保存任务描述",AutoSize=true};var cancelDescription=new Button {Text="取消描述修改",AutoSize=true};descriptionActions.Controls.Add(saveDescription);descriptionActions.Controls.Add(cancelDescription);
                var showSavedDescription=new Button{Text="查看已保存描述",AutoSize=true,Visible=false};
                descriptionActions.Controls.Add(showSavedDescription);
                var uploadedDescriptionFiles=new Dictionary<string,long>();
                string conflictingDescription=null,submittedDescription=null;
                int submittedDescriptionVersion=-1;
                descriptionPanel.Controls.Add(descriptionHeader,0,0);descriptionPanel.Controls.Add(descriptionEditor,0,1);descriptionPanel.Controls.Add(descriptionActions,0,2);
                var day=new ProgressDatePicker {Value=DateTime.Today,Dock=DockStyle.Fill};
                var progress=new ProgressHtmlEditor {Dock=DockStyle.Fill,AccessibleName="当天进展与更正，图片直接嵌入正文，双击查看大图，选中后可按退格或 Delete 删除"};
                var collaboratorGroup=new GroupBox {Text="其他协作人员当天进展",Dock=DockStyle.Fill,Visible=false,Padding=new Padding(8)};
                var collaboratorProgress=new ProgressHtmlEditor {Dock=DockStyle.Fill,AccessibleName="其他协作人员在所选日期的完整进展"};collaboratorProgress.SetReadOnly(true);collaboratorGroup.Controls.Add(collaboratorProgress);
                var sharedButton=new Button {Text="遗留事项 · 所有日期共享",Dock=DockStyle.Fill};
                sharedButton.Click+=delegate {ShowOutstanding(id,true);};
                var historyButton=new Button {Text="查看历史进展",Dock=DockStyle.Fill,AccessibleName="查看所有历史进展"};
                var reminderButton=new Button {Text="设置提醒",Dock=DockStyle.Fill,AccessibleName="设置任务提醒"};
                var exportButton=new Button {Text="导出",Dock=DockStyle.Fill,AccessibleName="导出任务为 Markdown"};exportButton.Click+=async delegate{await ExportMarkdown(id,taskTitle,dialog);};
                var navigationRow=new TableLayoutPanel {Dock=DockStyle.Fill,ColumnCount=4,RowCount=1,Margin=new Padding(0)};for(int column=0;column<4;column++)navigationRow.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,25));navigationRow.Controls.Add(historyButton,0,0);navigationRow.Controls.Add(sharedButton,1,0);navigationRow.Controls.Add(reminderButton,2,0);navigationRow.Controls.Add(exportButton,3,0);
                var save=new Button {Text="保存当天进展 (Ctrl+Enter)",Dock=DockStyle.Fill};
                var deleteTask=new Button {Text="删除此任务",Dock=DockStyle.Fill,BackColor=Color.Firebrick,ForeColor=Color.White,FlatStyle=FlatStyle.Flat};
                var actionRow=new TableLayoutPanel {Dock=DockStyle.Fill,ColumnCount=2,RowCount=1};actionRow.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,68));actionRow.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,32));actionRow.Controls.Add(save,0,0);actionRow.Controls.Add(deleteTask,1,0);
                var feedback=new Label {Dock=DockStyle.Fill,AutoEllipsis=true,UseMnemonic=false};
                var taskName=new TaskNameEditor(taskTitle,(original,title)=>SaveTaskName(id,original,title),delegate(string message){if(!dialog.IsDisposed)feedback.Text=message;});
                taskName.Saved+=async delegate {
                    taskTitle=taskName.SavedTitle;dialog.Text="每日进展 · "+taskTitle;
                    if(taskCache.ContainsKey(id))taskCache[id]["title"]=taskTitle;
                    try{await LoadTasks();}catch(Exception error){if(!dialog.IsDisposed)feedback.Text="任务名已保存，列表刷新失败："+error.Message;}
                };
                taskAppearance.SelectedIndexChanged+=delegate{SetLocalTaskAppearance(id,SelectedAppearance(taskAppearance));feedback.Text=taskCanInherit&&SelectedAppearance(taskAppearance)==""?"背景色已设为继承父任务，仅保存在本机。":"背景色已保存到本机，不会同步给协作成员。";};
                var referenceGroup=new GroupBox {Text="引用历史进展",Dock=DockStyle.Fill,Padding=new Padding(8)};
                var referenceLayout=new TableLayoutPanel {Dock=DockStyle.Fill,ColumnCount=1,RowCount=3};
                referenceLayout.RowStyles.Add(new RowStyle(SizeType.Absolute,40));referenceLayout.RowStyles.Add(new RowStyle(SizeType.Percent,100));referenceLayout.RowStyles.Add(new RowStyle(SizeType.Absolute,34));
                var choiceRow=new TableLayoutPanel {Dock=DockStyle.Fill,ColumnCount=2,RowCount=1,Margin=new Padding(0)};choiceRow.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,100));choiceRow.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,170));
                var chooseReferences=new Button {Text="引用历史进展",Dock=DockStyle.Fill,Margin=new Padding(0),AccessibleName="打开历史进展多选表格"};
                var toggleReferences=new LinkLabel {Text="",Dock=DockStyle.Fill,TextAlign=ContentAlignment.MiddleRight,Visible=false,AccessibleName="展开或收起已引用的历史进展"};choiceRow.Controls.Add(chooseReferences);choiceRow.Controls.Add(toggleReferences);
                var referenceList=new ListBox {Dock=DockStyle.Fill,HorizontalScrollbar=true,IntegralHeight=false,AccessibleName="已引用的历史进展"};
                var referenceActions=new FlowLayoutPanel {Dock=DockStyle.Fill,WrapContents=false};
                var previewReference=new Button {Text="查看快照",AutoSize=true,Enabled=false};var removeReference=new Button {Text="移除引用",AutoSize=true,Enabled=false};
                referenceActions.Controls.Add(previewReference);referenceActions.Controls.Add(removeReference);referenceLayout.Controls.Add(choiceRow);referenceLayout.Controls.Add(referenceList);referenceLayout.Controls.Add(referenceActions);referenceGroup.Controls.Add(referenceLayout);
                layout.Controls.Add(descriptionPanel,0,0);layout.Controls.Add(day,0,1);layout.Controls.Add(new FloatingEditorPopout(progress,dialog,save,feedback,()=> "当天进展 · "+taskTitle+" · "+day.Value.ToString("yyyy-MM-dd")).CreateHeader("当天进展与更正 · 支持粘贴图片、双击查看大图。"),0,2);layout.Controls.Add(progress,0,3);layout.Controls.Add(collaboratorGroup,0,4);layout.Controls.Add(referenceGroup,0,5);layout.Controls.Add(navigationRow,0,6);layout.Controls.Add(actionRow,0,7);layout.Controls.Add(feedback,0,8);var editorLayout=new TableLayoutPanel{Dock=DockStyle.Fill,ColumnCount=1,RowCount=2,Margin=Padding.Empty};editorLayout.RowStyles.Add(new RowStyle(SizeType.Absolute,58));editorLayout.RowStyles.Add(new RowStyle(SizeType.Percent,100));editorLayout.Controls.Add(taskName,0,0);editorLayout.Controls.Add(layout,0,1);dialog.Controls.Add(editorLayout);
                progress.ClipboardFailed+=delegate(object sender,ProgressClipboardErrorEventArgs error){feedback.Text="剪贴板操作失败："+error.Message;};
                descriptionEditor.ClipboardFailed+=delegate(object sender,ProgressClipboardErrorEventArgs error){feedback.Text="剪贴板操作失败："+error.Message;};
                int inlineImageDoubleClicks=0;
                progress.ImageDoubleClicked+=async delegate(object sender,ProgressEditorImageEventArgs image){inlineImageDoubleClicks++;try{await ShowProgressEditorImage(image,dialog,"每日进展图片");}catch(Exception error){feedback.Text="图片预览失败："+error.Message;}};
                collaboratorProgress.ImageDoubleClicked+=async delegate(object sender,ProgressEditorImageEventArgs image){try{await ShowProgressEditorImage(image,dialog,"协作成员进展图片");}catch(Exception error){feedback.Text="图片预览失败："+error.Message;}};
                descriptionEditor.ImageDoubleClicked+=async delegate(object sender,ProgressEditorImageEventArgs image){try{await ShowProgressEditorImage(image,dialog,"任务描述图片");}catch(Exception error){feedback.Text="图片预览失败："+error.Message;}};
                var uploadedProgressFiles=new Dictionary<string,long>();
                var pendingWrites=new Dictionary<string,PendingProgressWrite>();var drafts=new Dictionary<string,ProgressDraft>();var pictures=new List<PastedImage>();var references=new List<ProgressReference>();
                var visitedDraftDays=new HashSet<string>();
                string commentVersion=null,branchVersion="";
                string selectedDay="",originalBody="",originalText="",lastSaved="",lastCached="",originalDescription=task.ContainsKey("description")?Convert.ToString(task["description"]):"",originalDescriptionEditorHtml="",originalProgressEditorHtml="",originalReferenceSnapshot="";long commentId=0;string currentTeamId="";var mergedIds=new List<long>();var mergedTeamIds=new List<string>();int originalDescriptionVersion=0,originalProgressVersion=0;bool collaborativeProgress=false,needsProgressMerge=false,submitting=false,referenceExpanded=false,taskDeleted=false,loadingDay=false,switchingDay=false,descriptionExpanded=false,descriptionSaving=false,progressDraftRestored=false,updateDiscarded=false;
                taskName.CanSave=delegate{return !submitting && !descriptionSaving;};
                descriptionEditor.Html=await PrepareTaskDescriptionEditorHtml(id,originalDescription);originalDescriptionEditorHtml=descriptionEditor.Html;originalDescriptionVersion=descriptionEditor.ChangeVersion;
                bool? knownSharedTask=null;
                WarnIfTeamReadOnly(id,dialog,feedback,value=>knownSharedTask=value);
                Action renderImages=delegate { };
                Func<string> snapshot=delegate {string editorHtml=progress.Html;return json.Serialize(new {date=selectedDay,html=EditorContentLayout(editorHtml),images=ProgressEditorImageKeys(editorHtml),references=SerializeProgressReferences(references)});};
                Func<string> referenceSnapshot=delegate{return SerializeProgressReferences(references);};
                Func<bool> progressDirty=delegate{return !updateDiscarded && (progress.IsPastePending || ((progressDraftRestored || progress.ChangeVersion!=originalProgressVersion) && !SameProgressEditorContent(progress.Html,originalProgressEditorHtml)) || referenceSnapshot()!=originalReferenceSnapshot);};
                Func<bool> descriptionDirty=delegate{return !updateDiscarded && (descriptionEditor.IsPastePending || (descriptionEditor.ChangeVersion!=originalDescriptionVersion && !SameProgressEditorContent(descriptionEditor.Html,originalDescriptionEditorHtml)));};
                Action<bool> setDescriptionExpanded=delegate(bool expanded){descriptionExpanded=expanded;descriptionEditor.Visible=descriptionActions.Visible=expanded;descriptionPanel.RowStyles[2].Height=expanded?38:0;layout.RowStyles[0].Height=expanded?260:42;descriptionToggle.Text=expanded?"收起任务描述":"查看/编辑任务描述";if(expanded)descriptionEditor.FocusEditor();};
                showSavedDescription.Click+=async delegate{
                    if(conflictingDescription==null || descriptionSaving)return;
                    showSavedDescription.Enabled=false;
                    try{await ShowSavedTaskDescription(id,conflictingDescription,dialog);}
                    catch(Exception error){if(!dialog.IsDisposed)feedback.Text="读取已保存描述失败："+error.Message;}
                    finally{if(!dialog.IsDisposed)showSavedDescription.Enabled=true;}
                };
                Func<Task<bool>> writeDescription=async delegate {
                    if(descriptionSaving || taskName.Saving)return false;
                    descriptionSaving=true;saveDescription.Enabled=cancelDescription.Enabled=descriptionToggle.Enabled=false;
                    bool descriptionPersisted=false;
                    try {
                        if(!await descriptionEditor.FinishPaste(feedback))return false;
                        if(!descriptionDirty()){feedback.Text="任务描述没有需要保存的修改。";return true;}
                        descriptionEditor.SetReadOnly(true);
                        using(BeginFloatingSave()) {
                        string input=descriptionEditor.Html;
                        int version=descriptionEditor.ChangeVersion;
                        // A failed response must not upload the draft's pictures again.
                        string target=version==submittedDescriptionVersion?submittedDescription:input;
                        originalDescription=await WriteTaskText(id,"description",originalDescription,target,
                            (method,path,body)=>Api(method,path,body),async delegate{
                                submittedDescription=await PersistTaskDescriptionEditorImages(id,input,uploadedDescriptionFiles);
                                submittedDescriptionVersion=version;
                                return submittedDescription;
                            });
                        uploadedDescriptionFiles.Clear();submittedDescription=null;submittedDescriptionVersion=-1;
                        conflictingDescription=null;showSavedDescription.Visible=false;
                        descriptionPersisted=true;originalDescriptionEditorHtml=descriptionEditor.Html;originalDescriptionVersion=descriptionEditor.ChangeVersion;
                        descriptionEditor.Html=await PrepareTaskDescriptionEditorHtml(id,originalDescription);originalDescriptionEditorHtml=descriptionEditor.Html;originalDescriptionVersion=descriptionEditor.ChangeVersion;feedback.Text="任务描述已保存。";return true;
                        }
                    } catch(TaskTextConflict conflict) {
                        conflictingDescription=conflict.Latest;showSavedDescription.Visible=true;
                        feedback.Text="任务描述未保存："+conflict.Message;
                        return false;
                    } catch(Exception error){feedback.Text=descriptionPersisted?"任务描述已保存，显示刷新未完成。"+FloatingRefreshFailure(error):"任务描述未保存："+FloatingSaveFailure(error);return descriptionPersisted;}
                    finally{descriptionSaving=false;if(!dialog.IsDisposed){saveDescription.Enabled=cancelDescription.Enabled=descriptionToggle.Enabled=true;descriptionEditor.SetReadOnly(false);}}
                };
                descriptionToggle.Click+=delegate{if(!descriptionSaving)setDescriptionExpanded(!descriptionExpanded);};
                saveDescription.Click+=async delegate{await writeDescription();};
                cancelDescription.Click+=async delegate{
                    if(descriptionSaving)return;
                    descriptionSaving=true;saveDescription.Enabled=cancelDescription.Enabled=descriptionToggle.Enabled=false;
                    descriptionEditor.SetReadOnly(true);
                    try {
                        string current=conflictingDescription??originalDescription;
                        descriptionEditor.Html=await PrepareTaskDescriptionEditorHtml(id,current);
                        originalDescription=current;originalDescriptionEditorHtml=descriptionEditor.Html;originalDescriptionVersion=descriptionEditor.ChangeVersion;
                        uploadedDescriptionFiles.Clear();submittedDescription=null;submittedDescriptionVersion=-1;
                        conflictingDescription=null;showSavedDescription.Visible=false;
                        setDescriptionExpanded(false);feedback.Text="任务描述修改已取消。";
                    } catch(Exception error){feedback.Text="恢复已保存描述失败："+error.Message;}
                    finally{descriptionSaving=false;if(!dialog.IsDisposed){saveDescription.Enabled=cancelDescription.Enabled=descriptionToggle.Enabled=true;descriptionEditor.SetReadOnly(false);}}
                };
                Action stash=delegate {if(updateDiscarded || selectedDay=="")return;if(progressDirty())drafts[selectedDay]=new ProgressDraft {Html=progress.Html,BaseVersion=commentVersion,BranchVersion=branchVersion,References=references.Select(item=>item.Copy()).ToList()};else drafts.Remove(selectedDay);};
                Action cacheSelectedDay=delegate {
                    if(selectedDay=="")return;stash();ProgressDraft cached;
                    if(drafts.TryGetValue(selectedDay,out cached)){string current=snapshot();if(current!=lastCached){WriteDraftCache("progress",id,selectedDay,cached);lastCached=current;}feedback.Text="草稿已自动缓存到 .cache，内容尚未保存；点击保存后才会正式提交。";}
                    else {DeleteDraftCache("progress",id,selectedDay);lastCached="";}
                };
                List<Dictionary<string,object>> visibleHistory=null;
                Action<List<Dictionary<string,object>>,List<Dictionary<string,object>>> setHistory=(latest,daily)=> {
                    history=latest;visibleHistory=daily;day.SetMarkedDates(VisibleProgressDates(daily));
                };
                string displayedMembers="";
                Func<IEnumerable<Dictionary<string,object>>,string> memberHtml=records=>
                    String.Join("",VisibleProgressHistoryRows(id,records).Select(row=>row.Html));
                Action<string,string> showMembers=(source,prepared)=> {
                    collaboratorProgress.Html=prepared;displayedMembers=source;
                    collaboratorGroup.Visible=source!="";layout.RowStyles[4].Height=source!=""?180:0;
                };
                Action refreshReferences=delegate {
                    var selected=referenceList.SelectedItem as ProgressReference;referenceList.BeginUpdate();referenceList.Items.Clear();foreach(var reference in references)referenceList.Items.Add(reference);referenceList.EndUpdate();
                    if(selected!=null)referenceList.SelectedItem=references.FirstOrDefault(item=>item.Id==selected.Id);if(referenceList.SelectedIndex<0 && references.Count>0)referenceList.SelectedIndex=0;
                    int choices=visibleHistory.Select(note=>DayOf(note)).Distinct().Count(date=>String.CompareOrdinal(date,selectedDay)<0 && !references.Any(item=>item.Date==date));chooseReferences.Enabled=choices>0;previewReference.Enabled=removeReference.Enabled=referenceList.SelectedIndex>=0;
                    toggleReferences.Visible=references.Count>0;toggleReferences.Text=referenceExpanded?"收起引用的历史进展":"展开引用的历史进展（"+references.Count+"）";
                    referenceList.Visible=referenceActions.Visible=referenceExpanded && references.Count>0;layout.RowStyles[5].Height=referenceList.Visible?230:82;
                    referenceLayout.RowStyles[2].Height=referenceActions.Visible?34:0;
                    referenceGroup.Text="引用历史进展";
                };
                bool loadedDay=false,savingDrafts=false;
                Action restoreSelectedDay=delegate {
                    if(!dialog.IsDisposed && selectedDay!="")day.Value=DateTime.ParseExact(selectedDay,"yyyy-MM-dd",System.Globalization.CultureInfo.InvariantCulture);
                };
                bool reviewRequired=false,preparingProgressSave=false;
                Action<bool> setReviewRequired=delegate(bool value) {
                    reviewRequired=value;historyButton.AccessibleName=historyButton.Text=value?"核对最新进展":"查看历史进展";
                };
                int historyGeneration=0;
                bool refreshingProgress=false;
                Func<bool> canRefreshProgress=()=>!dialog.IsDisposed && !loadingDay && !switchingDay && !submitting &&
                    !preparingProgressSave && !savingDrafts && !updateDiscarded && historyButton.Enabled;
                Func<List<Dictionary<string,object>>,bool,Task> loadDay=async delegate(List<Dictionary<string,object>> reviewed,bool reopening) {
                    int generation=++historyGeneration;
                    if(!reopening)loadingDay=true;
                    try {
                    if(loadedDay && !reopening){
                        progress.SetReadOnly(true);referenceGroup.Enabled=false;deleteTask.Enabled=false;
                        feedback.Text="正在读取所选日期的进展…";
                    }
                    var nextHistory=reviewed??(loadedDay?await ReadHistory(id):history);
                    if(dialog.IsDisposed || generation!=historyGeneration)return;
                    string targetDay=day.Value.ToString("yyyy-MM-dd");
                    var daily=DailyHistory(nextHistory);
                    var byAuthor=ProgressByAuthor(daily,targetDay);
                    bool nextCollaborative=knownSharedTask ?? nextHistory.Select(note=>ReadFloatingTeamMarker((string)note["comment"]))
                        .Any(marker=>marker!=null && !String.IsNullOrEmpty(marker.id) && !marker.id.StartsWith(LocalProgressMarkerPrefix,StringComparison.Ordinal));
                    var records=byAuthor[true].ToList();
                    string collaboratorHtml=memberHtml(byAuthor[false]);
                    // Do not publish a new date or change its saved baseline until both
                    // editors are ready. A late read must never cache yesterday's text as today's.
                    string nextBody=String.Join("",records.Select(note=>ProgressBody((string)note["comment"],id)));
                    string nextBranchVersion=String.Join("",records.OfType<ConcurrentProgress>().Select(row=>row.BranchVersion));
                    // A late ancestor can refine the displayed merge without a
                    // new head. Only the local draft tracks this extra digest.
                    if(nextBranchVersion!="")nextBranchVersion+=CommentDigest(nextBody);
                    long nextId=records.Count==0?0:Convert.ToInt64(records.Last()["id"]);
                    string nextVersion=records.Count==0?"":ProgressBaseVersion(records.Last());
                    bool changed=nextId!=commentId || nextVersion!=commentVersion || nextBranchVersion!=branchVersion ||
                        ((records.Count>1 || needsProgressMerge) && nextBody!=originalBody);
                    bool refreshMembers=!reopening || collaboratorHtml!=displayedMembers;
                    var preparedCollaborators=refreshMembers?await PrepareInlineEditorHtml(id,collaboratorHtml,true,true):null;
                    if(dialog.IsDisposed || generation!=historyGeneration || targetDay!=day.Value.ToString("yyyy-MM-dd"))return;
                    bool replace=!reopening || (changed && !reviewRequired && !pendingWrites.ContainsKey(targetDay) && !progressDirty());
                    var preparedProgress=replace?await PrepareProgressEditorHtml(id,nextBody):null;
                    if(dialog.IsDisposed || generation!=historyGeneration || targetDay!=day.Value.ToString("yyyy-MM-dd"))return;
                    if(reopening && !canRefreshProgress())return;
                    setHistory(nextHistory,daily);
                    selectedDay=targetDay;collaborativeProgress=nextCollaborative;
                    if(refreshMembers)showMembers(collaboratorHtml,preparedCollaborators);
                    // Reopening is non-blocking: the user may have typed in either
                    // editor during the read or even the last picture download.
                    if(reopening && (!replace || progressDirty())) {
                        refreshReferences();
                        if(changed) {
                            setReviewRequired(true);
                            feedback.Text="当前输入已保留。此日期另有同步变更，请点击“核对最新进展”。";
                        }
                        return;
                    }
                    branchVersion=nextBranchVersion;
                    commentId=nextId;
                    needsProgressMerge=records.Count>1 && branchVersion=="";
                    commentVersion=nextVersion;
                    mergedIds=records.Select(note=>Convert.ToInt64(note["id"])).Concat(records.SelectMany(note=>MergedIds((string)note["comment"]))).Where(value=>value!=commentId).Distinct().ToList();
                    currentTeamId=records.Select(note=>ReadFloatingTeamMarker((string)note["comment"])).Where(marker=>marker!=null).Select(marker=>marker.id).LastOrDefault()??"";
                    mergedTeamIds=records.Select(note=>ReadFloatingTeamMarker((string)note["comment"])).Where(marker=>marker!=null).Select(marker=>marker.id).Concat(records.SelectMany(note=>TeamMergedIds((string)note["comment"]))).Distinct(StringComparer.Ordinal).ToList();
                    originalBody=nextBody;originalText=Plain(Regex.Replace(originalBody,"<img[^>]*>","",RegexOptions.IgnoreCase));
                    references=records.SelectMany(note=>SplitProgressReferences((string)note["comment"],id).References).GroupBy(item=>item.Id).Select(group=>group.First().Copy()).ToList();
                    progress.Html=preparedProgress;pictures=new List<PastedImage>();originalProgressEditorHtml=progress.Html;originalProgressVersion=progress.ChangeVersion;originalReferenceSnapshot=referenceSnapshot();progressDraftRestored=false;lastSaved=snapshot();ProgressDraft restored=null;
                    // Once a day has been opened, stash() is authoritative even
                    // when the user reverted the draft before reviewing a conflict.
                    if(!reopening && !drafts.TryGetValue(selectedDay,out restored) && visitedDraftDays.Add(selectedDay))
                        restored=ReadDraftCache<ProgressDraft>("progress",id,selectedDay);
                    // A second device can publish an older sibling without
                    // changing the primary SHA. A draft may not have seen it.
                    setReviewRequired(reviewed==null && restored!=null && ((restored.BaseVersion!=null && restored.BaseVersion!=commentVersion) ||
                        (restored.BranchVersion??"")!=branchVersion));
                    if(restored!=null){if(reviewed==null){commentVersion=restored.BaseVersion??commentVersion;branchVersion=restored.BranchVersion??"";}progress.Html=!String.IsNullOrWhiteSpace(restored.Html)?restored.Html:ProgressTextHtml(restored.Text??"")+String.Join("",(restored.Pictures??new List<PastedImage>()).Select(picture=>"<p><img src=\"data:image/png;base64,"+Convert.ToBase64String(picture.Bytes)+"\"></p>"));references=(restored.References??new List<ProgressReference>()).Select(item=>item.Copy()).ToList();progressDraftRestored=true;drafts[selectedDay]=restored;lastCached=snapshot();}
                    else lastCached="";
                    refreshReferences();feedback.Text=restored!=null?"已恢复 .cache 中的草稿，内容尚未保存；点击保存后才会正式提交。":records.Count==0?"此日期尚无进展。修改后会缓存到 .cache，点击保存才会提交。":"已载入当天合并内容；修改后会缓存到 .cache，点击保存才会提交。";loadedDay=true;
                    if(branchVersion!="")feedback.Text=ConcurrentProgressHint+"。已合并显示同日的进展，请核对内容并编辑后再保存。";
                    if(reviewRequired)feedback.Text="此日期已有其他版本。请点击“核对最新进展”，当前草稿已保留。";
                    } finally {
                        if(!reopening) {
                            loadingDay=false;
                            if(!dialog.IsDisposed){progress.SetReadOnly(false);referenceGroup.Enabled=true;deleteTask.Enabled=true;}
                        }
                    }
                };
                // Only an explicit request for this already-open task refreshes
                // it. Switching focus between the owner and popout never polls.
                editorEntry.Reopened=async delegate {
                    if(refreshingProgress || !canRefreshProgress())return;
                    refreshingProgress=true;
                    int expected=historyGeneration+1;
                    try {await loadDay(null,true);}
                    catch(Exception error) {
                        if(canRefreshProgress() && expected==historyGeneration)feedback.Text="重新读取进展失败，当前内容已保留。"+FloatingRefreshFailure(error);
                    } finally {refreshingProgress=false;}
                };
                Func<Task> switchDay=async delegate {
                    if(submitting || switchingDay || savingDrafts)return;
                    switchingDay=true;
                    try {
                        if(!await progress.FinishPaste(feedback))return;
                        while(!submitting && !dialog.IsDisposed && selectedDay!=day.Value.ToString("yyyy-MM-dd")) {
                            if(autoSaveEnabled)cacheSelectedDay();else stash();
                            await loadDay(null,false);
                        }
                    } catch(Exception error){
                        restoreSelectedDay();
                        if(!dialog.IsDisposed)feedback.Text="所选日期读取失败："+error.Message;
                    } finally {switchingDay=false;}
                };
                Task dateSwitchTask=Task.FromResult(0);
                await loadDay(null,false);day.ValueChanged+=delegate {if(!submitting && !switchingDay)dateSwitchTask=switchDay();};
                progress.HtmlChanged+=delegate{if(!loadingDay && !submitting)feedback.Text="进展编辑仅缓存到 .cache；点击保存后才会正式提交。";};
                toggleReferences.LinkClicked+=delegate{referenceExpanded=!referenceExpanded;refreshReferences();};
                referenceList.SelectedIndexChanged+=delegate{previewReference.Enabled=removeReference.Enabled=referenceList.SelectedIndex>=0;};
                Func<bool,Task> selectReferences=async delegate(bool verifyPicker) {
                    if(submitting)return;historyGeneration++;string targetDay=selectedDay;
                    submitting=true;day.Enabled=false;save.Enabled=false;deleteTask.Enabled=false;sharedButton.Enabled=false;historyButton.Enabled=false;referenceGroup.Enabled=false;feedback.Text="正在读取所选日期的最新进展…";
                    try {
                        var latest=await ReadHistory(id);
                        if(dialog.IsDisposed || selectedDay!=targetDay)return;
                        setHistory(latest,DailyHistory(latest));var selected=SelectProgressReferences(id,targetDay,history,references,dialog,verifyPicker);int added=0;
                        foreach(string sourceDay in selected)if(!references.Any(item=>item.Date==sourceDay)){references.Add(ReferenceForDay(id,sourceDay,targetDay,history));added++;}
                        if(added>0){referenceExpanded=true;refreshReferences();referenceList.SelectedIndex=references.Count-1;feedback.Text="已添加 "+added+" 条引用。请在上方填写当天更正，保存后原记录不变。";}else {refreshReferences();feedback.Text="未添加引用。";}
                    } catch(Exception e){if(!dialog.IsDisposed)feedback.Text=e.Message;}
                    finally{if(!dialog.IsDisposed){submitting=false;day.Enabled=true;save.Enabled=true;deleteTask.Enabled=true;sharedButton.Enabled=true;historyButton.Enabled=true;referenceGroup.Enabled=true;}}
                };
                chooseReferences.Click+=async delegate {await selectReferences(false);};
                reminderButton.Click+=async delegate {if(submitting)return;reminderButton.Enabled=false;try{if(await ShowReminderEditor(id,null,dialog)){await LoadTasks();feedback.Text="提醒已保存，并已同步到网页模式。";}}catch(Exception e){feedback.Text="提醒未保存："+e.Message;}finally{if(!dialog.IsDisposed)reminderButton.Enabled=true;}};
                historyButton.Click+=async delegate {
                    if(submitting || switchingDay || savingDrafts || preparingProgressSave)return;
                    int generation=++historyGeneration;
                    bool review=reviewRequired;
                    string targetDay=selectedDay;
                    historyButton.Enabled=false;
                    if(review){submitting=true;day.Enabled=save.Enabled=referenceGroup.Enabled=false;}
                    feedback.Text="正在读取最新进展…";
                    try {
                        var latest=await ReadHistory(id);
                        if(dialog.IsDisposed || generation!=historyGeneration || selectedDay!=targetDay)return;
                        if(review) {
                            if(!await progress.FinishPaste(feedback))return;
                            progress.SetReadOnly(true);
                            if(!await ShowProgressHistory(id,taskTitle,latest,dialog,reviewDate:targetDay)) {
                                feedback.Text="未更改当前草稿，核对后可继续编辑。";return;
                            }
                            // Use exactly the version the user reviewed. A newer edit will
                            // be detected again by the next conditional write.
                            stash();
                            pendingWrites.Remove(targetDay);
                            await loadDay(latest,false);
                            lastCached="";
                            stash();
                            feedback.Text=drafts.ContainsKey(targetDay)?"已保留当前输入，请合并需要的改动后再保存。":"已载入核对后的最新进展。";
                        } else {
                            setHistory(latest,DailyHistory(latest));
                            await ShowProgressHistory(id,taskTitle,history,dialog);
                            feedback.Text="历史进展已关闭，可继续编辑。";
                        }
                    } catch(Exception error){if(!dialog.IsDisposed)feedback.Text="历史进展读取失败："+error.Message;}
                    finally{
                        if(!dialog.IsDisposed){
                            historyButton.Enabled=true;
                            if(review){submitting=false;day.Enabled=save.Enabled=referenceGroup.Enabled=true;progress.SetReadOnly(false);}
                        }
                    }
                };
                removeReference.Click+=delegate{if(submitting || referenceList.SelectedIndex<0)return;references.RemoveAt(referenceList.SelectedIndex);refreshReferences();feedback.Text="引用已移除，保存后生效；原记录不变。";};
                previewReference.Click+=async delegate {var item=referenceList.SelectedItem as ProgressReference;if(item!=null)await ShowReferenceSnapshot(item,dialog);};
                Func<bool,Task<bool>> write=async delegate(bool finish) {
                    if(preparingProgressSave)return false;
                    if(submitting || descriptionSaving || taskName.Saving){feedback.Text="正在保存其他内容，请稍后再试。";return false;}
                    if(loadingDay || switchingDay || progress.IsPastePending) {
                        string requestedDay=day.Value.ToString("yyyy-MM-dd");
                        preparingProgressSave=true;save.Enabled=false;day.Enabled=false;
                        try {
                            if(loadingDay || switchingDay) {
                                feedback.Text="正在读取所选日期，读取完成后将保存。";
                                await dateSwitchTask;
                            }
                            if(dialog.IsDisposed)return false;
                            if(!await progress.FinishPaste(feedback))return false;
                        } catch(Exception error){
                            if(!dialog.IsDisposed)feedback.Text=error.Message;
                            return false;
                        } finally {preparingProgressSave=false;if(!dialog.IsDisposed)save.Enabled=day.Enabled=true;}
                        if(dialog.IsDisposed || submitting || descriptionSaving || taskName.Saving ||
                            loadingDay || switchingDay || selectedDay!=requestedDay)return false;
                    }
                    if(selectedDay!=day.Value.ToString("yyyy-MM-dd")){feedback.Text="正在切换日期，请核对当前日期后再保存。";return false;}
                    if(String.IsNullOrWhiteSpace(Plain(progress.Html)) && progress.ImageCount==0 && references.Count==0 && commentId==0){feedback.Text="请先填写当天进展、粘贴图片或添加历史引用，再保存。";return false;}
                    if(!progressDirty() && !needsProgressMerge){if(finish)feedback.Text="没有需要保存的修改。";return true;}

                    submitting=true;day.Enabled=false;save.Enabled=false;deleteTask.Enabled=false;sharedButton.Enabled=false;historyButton.Enabled=false;referenceGroup.Enabled=false;progress.SetReadOnly(true);feedback.Text="正在保存当天进展…";
                    historyGeneration++;
                    bool persisted=false;
                    try {
                        using(BeginFloatingSave())
                        using(BeginUndoGroup()) {
                        var legacyOutstanding=ReadShared(history);
                        if(legacyOutstanding.CommentId==0 && legacyOutstanding.Items.Count>0)await WriteShared(id,legacyOutstanding);
                        bool appendProgress=branchVersion!="" || (knownSharedTask ?? collaborativeProgress);
                        if(reviewRequired || (commentId==0)!=(commentVersion=="")) {
                            setReviewRequired(true);
                            throw new Exception("此日期已有其他版本，当前输入已保留。请点击“核对最新进展”。");
                        }
                        PendingProgressWrite pending;pendingWrites.TryGetValue(selectedDay,out pending);
                        string signature=snapshot();
                        if(pending!=null && pending.Signature!=signature) {
                            // Typing continued after an unconfirmed save. Advance the
                            // baseline only if the exact write is still current.
                            var candidates=await ReadHistory(id);
                            var receipt=pending.Receipt(DailyHistory(candidates),selectedDay);
                            if(receipt!=null) {
                                string stored=(string)receipt["comment"];
                                commentId=Convert.ToInt64(receipt["id"]);commentVersion=CommentDigest(stored);
                                currentTeamId=pending.TeamId;mergedIds=MergedIds(stored);mergedTeamIds=TeamMergedIds(stored);
                                branchVersion="";
                            } else if(candidates.Any(row=>{
                                string html=(string)row["comment"];
                                var marker=ReadFloatingTeamMarker(html);
                                return marker!=null && marker.id==pending.TeamId &&
                                    (ArchivedProgress(row) || Convert.ToInt64(row["id"])!=commentId || CommentDigest(html)!=commentVersion);
                            })) {
                                setReviewRequired(true);
                                throw new Exception("上次提交的进展已有其他版本，请点击“核对最新进展”。");
                            }
                        }
                        // An empty day is a version too. A concurrent first entry or an
                        // unseen team revision must not silently become the previous edit.
                        string expectedVersion=commentId==0?CommentDigest(""):commentVersion;
                        bool samePending=pending!=null && pending.Signature==signature;
                        string body=samePending?pending.Body:await PersistProgressEditorImages(id,progress.Html,uploadedProgressFiles);
                        string newTeamId=samePending?pending.TeamId:appendProgress?Guid.NewGuid().ToString("N"):
                            !String.IsNullOrWhiteSpace(currentTeamId)?currentTeamId:LocalProgressMarkerPrefix+Guid.NewGuid().ToString("N");
                        var submitted=new PendingProgressWrite{Signature=signature,Body=body,TeamId=newTeamId};
                        pendingWrites[selectedDay]=submitted;
                        long savedId;
                        var absorbedIds=mergedIds;
                        var absorbedTeamIds=mergedTeamIds;
                        if(appendProgress) {
                            absorbedIds=mergedIds.Concat(commentId>0?new[]{commentId}:new long[0]).Distinct().ToList();
                            absorbedTeamIds=mergedTeamIds.Concat(String.IsNullOrWhiteSpace(currentTeamId)?new string[0]:new[]{currentTeamId}).Distinct(StringComparer.Ordinal).ToList();
                            string numericAttribute=absorbedIds.Count==0?"":" data-tasktrace-merged=\""+String.Join(",",absorbedIds)+"\"";
                            string teamAttribute=absorbedTeamIds.Count==0?"":" data-tasktrace-team-merged=\""+WebUtility.HtmlEncode(String.Join(",",absorbedTeamIds))+"\"";
                            string comment="<h3"+numericAttribute+teamAttribute+">每日进展 · "+day.Value.ToString("yyyy-MM-dd")+"</h3>"+body+SerializeProgressReferences(references)+FloatingTeamMarkerHtml(newTeamId,Environment.UserName);
                            savedId=await SaveProgressComment(id,0,comment,true,expectedVersion,submitted);
                        } else {
                            savedId=await SaveProgress(id,day.Value,Plain(body),"",null,commentId,body,mergedIds,references,newTeamId,
                                expectedVersion,submitted);
                        }
                        // A replay may acknowledge a historical row. Verify it before
                        // clearing the draft or changing the editor's saved baseline.
                        var latest=submitted.History;
                        submitted.History=null;
                        List<Dictionary<string,object>> verifiedDaily=null;
                        if(samePending || submitted.Retried) {
                            latest=latest??await ReadHistory(id);
                            verifiedDaily=DailyHistory(latest);
                            var receipt=submitted.Receipt(verifiedDaily,selectedDay);
                            if(receipt==null || Convert.ToInt64(receipt["id"])!=savedId || (string)receipt["comment"]!=submitted.Stored) {
                                setReviewRequired(true);
                                throw new Exception("上次提交的进展已有其他版本或已删除，请点击“核对最新进展”。");
                            }
                        }
                        commentId=savedId;commentVersion=CommentDigest(submitted.Stored??submitted.Comment);
                        mergedIds=absorbedIds;mergedTeamIds=absorbedTeamIds;currentTeamId=newTeamId;
                        persisted=true;setReviewRequired(false);pendingWrites.Remove(selectedDay);uploadedProgressFiles.Clear();needsProgressMerge=false;branchVersion="";originalBody=body;originalText=Plain(body);
                        originalProgressEditorHtml=progress.Html;originalProgressVersion=progress.ChangeVersion;progressDraftRestored=false;originalReferenceSnapshot=referenceSnapshot();lastSaved=snapshot();drafts.Remove(selectedDay);DeleteDraftCache("progress",id,selectedDay);lastCached="";
                        progress.Html=await PrepareProgressEditorHtml(id,body);originalProgressEditorHtml=progress.Html;originalProgressVersion=progress.ChangeVersion;
                        latest=latest??await ReadHistory(id);
                        setHistory(latest,verifiedDaily??DailyHistory(latest));refreshReferences();
                        var byAuthor=ProgressByAuthor(visibleHistory,selectedDay);
                        var own=byAuthor[true].LastOrDefault();
                        // Only the acknowledged write is a safe baseline. A sibling
                        // may arrive with an older timestamp and the same primary SHA.
                        setReviewRequired(own==null || own is ConcurrentProgress || Convert.ToInt64(own["id"])!=commentId ||
                            ProgressBaseVersion(own)!=commentVersion);
                        string members=memberHtml(byAuthor[false]);
                        if(members!=displayedMembers)showMembers(members,await PrepareInlineEditorHtml(id,members,true,true));
                        feedback.Text=reviewRequired?"本次进展已保存，另有同步变更。请点击“核对最新进展”后继续编辑。":"当天进展已正式保存，可以继续编辑。";
                        }
                        return true;
                    } catch(Exception error){
                        var conflict=error as FloatingApiException;
                        if(!persisted && conflict!=null && (conflict.Code==4098 || (conflict.Status==404 && conflict.Method=="PUT" && conflict.Path=="/tasks/"+id+"/comments/"+commentId))) {
                            setReviewRequired(true);
                            feedback.Text="进展已有其他版本或已删除。请点击“核对最新进展”，当前输入已保留。";
                        } else feedback.Text=persisted?"当天进展已保存，显示刷新未完成。"+FloatingRefreshFailure(error):"保存未完成，内容已保留："+FloatingSaveFailure(error);
                        return persisted;
                    }
                    finally{submitting=false;day.Enabled=save.Enabled=!savingDrafts;deleteTask.Enabled=true;sharedButton.Enabled=true;historyButton.Enabled=true;referenceGroup.Enabled=true;progress.SetReadOnly(false);}
                };
                save.Click+=async delegate {await write(true);};
                var autoTimer=new Timer {Interval=autoSaveSeconds*1000};autoTimer.Tick+=delegate {if(autoSaveEnabled && !loadingDay && !switchingDay && !savingDrafts && !preparingProgressSave && !submitting && !progress.IsPastePending && progressDirty())try{cacheSelectedDay();}catch(Exception e){feedback.Text="草稿缓存失败："+e.Message+"；内容仍在当前窗口中。";}};autoTimer.Start();
                Action discardTaskEditorChanges=delegate{
                    updateDiscarded=true;
                    taskName.Discard();
                    autoTimer.Stop();
                    // Discard only dates opened in this editor. Other dates can still
                    // contain recovered drafts from an earlier session.
                    foreach(var date in drafts.Keys)DeleteDraftCache("progress",id,date);
                    DeleteDraftCache("progress",id,selectedDay);
                    drafts.Clear();pendingWrites.Clear();uploadedProgressFiles.Clear();
                    lastCached="";
                    originalProgressEditorHtml=progress.Html;
                    originalProgressVersion=progress.ChangeVersion;
                    originalReferenceSnapshot=referenceSnapshot();
                    progressDraftRestored=false;
                    lastSaved=snapshot();
                    originalDescriptionEditorHtml=descriptionEditor.Html;
                    originalDescriptionVersion=descriptionEditor.ChangeVersion;
                };
                deleteTask.Click+=async delegate {
                    if(loadingDay || switchingDay || savingDrafts || preparingProgressSave || submitting || descriptionSaving || taskName.Saving || MessageBox.Show(dialog,"确定删除任务“"+TaskTitle(id)+"”？别人共享的任务仅从本机移除，已保存的修改会继续同步，成功后清理本机副本。可按 Ctrl+Z 撤销。","删除任务",MessageBoxButtons.YesNo,MessageBoxIcon.Warning)!=DialogResult.Yes)return;
                    submitting=true;day.Enabled=false;save.Enabled=false;deleteTask.Enabled=false;sharedButton.Enabled=false;historyButton.Enabled=false;referenceGroup.Enabled=false;progress.SetReadOnly(true);feedback.Text="正在删除任务…";
                    try {await Api("DELETE","/tasks/"+id,null);await RefreshUndo();taskDeleted=true;submitting=false;dialog.Close();}
                    catch(Exception e){feedback.Text=e.Message;}
                    finally{if(!dialog.IsDisposed){submitting=false;day.Enabled=true;save.Enabled=true;deleteTask.Enabled=true;sharedButton.Enabled=true;historyButton.Enabled=true;referenceGroup.Enabled=true;progress.SetReadOnly(false);}}
                };
                dialog.KeyPreview=true;dialog.KeyDown+=delegate(object sender,KeyEventArgs e){
                    if(e.Control && e.KeyCode==Keys.Enter){e.SuppressKeyPress=true;if(taskName.ContainsFocus)taskName.SaveButton.PerformClick();else if(descriptionEditor.ContainsFocus)saveDescription.PerformClick();else save.PerformClick();}
                };
                Exception verificationError=null;
                if(verify)dialog.Shown+=async delegate {
                    try {
                        autoTimer.Stop();
                        if(!dialog.ShowInTaskbar)throw new Exception("Progress editor must have its own taskbar entry");
                        if(dialog.Modal || dialog.Owner!=null || !dialog.MinimizeBox || !Enabled)throw new Exception("Progress editor must keep the floating window movable and minimizable");
                        await Task.Delay(120);if(descriptionDirty())throw new Exception("Opening an unchanged task description was treated as an unsaved edit");
                        if(descriptionEditor.Visible || layout.RowStyles[0].Height!=42)throw new Exception("Task description editor must be collapsed by default");
                        descriptionToggle.PerformClick();if(!descriptionEditor.Visible || layout.RowStyles[0].Height<=42)throw new Exception("Task description editor did not expand");
                        string descriptionBefore=originalDescription;if(!descriptionEditor.SimulateUserHtmlForTest("<p>悬浮窗任务描述编辑验收</p>") || !descriptionDirty() || !await writeDescription())throw new Exception("Task description editor did not save an edit");
                        var editedDescription=await Api("GET","/tasks/"+id,null);if(!Convert.ToString(editedDescription["description"]).Contains("悬浮窗任务描述编辑验收"))throw new Exception("Task description edit was not persisted");
                        if(!descriptionEditor.SimulateUserHtmlForTest(descriptionBefore) || !await writeDescription())throw new Exception("Task description editor did not restore its original value");descriptionToggle.PerformClick();
                        stash();if(drafts.Count!=0)throw new Exception("Opening an unchanged progress editor was treated as an unsaved edit");
                        var chooseBounds=dialog.RectangleToClient(chooseReferences.RectangleToScreen(chooseReferences.ClientRectangle));
                        if(chooseReferences.Height<28 || !dialog.ClientRectangle.Contains(chooseBounds))throw new Exception("Reference picker button is clipped in progress dialog");
                        if(day.VisibleMarkedDatesForTest()<3)throw new Exception("Progress calendar did not mark existing dates");
                        if(!day.CalendarHasTodayButtonForTest())throw new Exception("Progress calendar did not expose the return-to-today button");
                        var historyBounds=dialog.RectangleToClient(historyButton.RectangleToScreen(historyButton.ClientRectangle));if(historyButton.Height<28 || !dialog.ClientRectangle.Contains(historyBounds))throw new Exception("All-progress history button is clipped in progress dialog");
                        if(expectSavedImage && !Regex.IsMatch(originalBody,@"<img\b",RegexOptions.IgnoreCase))throw new Exception("Saved progress image was not loaded into the editor");
                        if(Regex.IsMatch(originalBody,@"<img\b",RegexOptions.IgnoreCase) && progress.ImageCount==0)throw new Exception("Saved progress images were not embedded in the editor");
                        byte[] previewBytes;using(var previewBitmap=new Bitmap(64,40))using(var previewStream=new MemoryStream()){using(var canvas=Graphics.FromImage(previewBitmap))canvas.Clear(Color.CornflowerBlue);previewBitmap.Save(previewStream,System.Drawing.Imaging.ImageFormat.Png);previewBytes=previewStream.ToArray();}
                        int imageCountBefore=progress.ImageCount;progress.InsertImage(previewBytes);if(progress.ImageCount!=imageCountBefore+1)throw new Exception("Pasted progress image was not embedded in the editor");
                        if(!progress.SimulateFirstImageDoubleClickForTest())throw new Exception("Progress image did not expose double-click preview");await Task.Delay(80);if(inlineImageDoubleClicks==0)throw new Exception("Progress image double-click did not open the preview");
                        using(var imageBitmap=new Bitmap(dialog.Width,dialog.Height)){dialog.DrawToBitmap(imageBitmap,new Rectangle(Point.Empty,dialog.Size));imageBitmap.Save(Path.Combine(data,"floating-progress-inline-images-test.png"));}
                        await ShowImagePreview(new GalleryImage{Bytes=previewBytes,Caption="每日进展内嵌图片验收"},dialog,true);
                        await ShowProgressHistory(id,taskTitle,history,dialog,true);
                        using(var calendar=day.RenderCalendarForTest())calendar.Save(Path.Combine(data,"floating-progress-calendar-test.png"));
                        DateTime beforeOutside=day.Value;day.OpenCalendarForTest();if(!day.CalendarVisibleForTest())throw new Exception("Progress calendar did not open modelessly");day.SimulateCalendarOutsideClickForTest();if(day.CalendarVisibleForTest() || day.Value!=beforeOutside)throw new Exception("Clicking outside progress calendar did not cancel selection");
                        var choices=DailyHistory(history).Select(note=>DayOf(note)).Distinct().Where(date=>String.CompareOrdinal(date,selectedDay)<0 && !references.Any(item=>item.Date==date)).OrderByDescending(date=>date).ToList();
                        if(choices.Count<2 || choices.Any(date=>String.CompareOrdinal(date,selectedDay)>=0))throw new Exception("Reference table choices are not earlier than selected day");
                        string first=choices[0],second=choices[1];
                        var sourceRecord=DailyHistory(history).First(note=>DayOf(note)==first);string sourceOriginal=(string)sourceRecord["comment"];
                        await Api("PUT","/tasks/"+id+"/comments/"+sourceRecord["id"],new {comment=sourceOriginal+"<p>引用时的最新内容</p>"});
                        await selectReferences(true);if(references.Count!=2 || !references.Any(item=>item.Date==first && item.Html.Contains("引用时的最新内容")) || !references.Any(item=>item.Date==second))throw new Exception("Multi-select reference table did not use latest source history");
                        await Api("PUT","/tasks/"+id+"/comments/"+sourceRecord["id"],new {comment=sourceOriginal});
                        if(!references.Any(item=>item.Date==first && item.Html.Contains("引用时的最新内容")))throw new Exception("Reference snapshot changed when its source changed");
                        if(DailyHistory(history).Select(note=>DayOf(note)).Distinct().Where(date=>String.CompareOrdinal(date,selectedDay)<0 && !references.Any(item=>item.Date==date)).Contains(first))throw new Exception("Duplicate reference prevention failed");
                        if(!progress.SimulateUserHtmlForTest(ProgressTextHtml("本日更正：以新结论为准")))throw new Exception("Progress editor was not ready for correction input");string draftSnapshot=snapshot();day.Value=DateTime.Today.AddDays(1);await dateSwitchTask;if(references.Count!=0)throw new Exception("Reference draft leaked to other date");day.Value=DateTime.Today;await dateSwitchTask;if(snapshot()!=draftSnapshot)throw new Exception("Reference date draft did not restore");
                        await write(false);if(snapshot()!=lastSaved)throw new Exception("Reference automatic save failed: "+feedback.Text);
                        var saved=SplitProgressReferences((string)(await ReadHistory(id)).First(note=>Convert.ToInt64(note["id"])==commentId)["comment"],id);if(saved.References.Count!=2 || Plain(ProgressBody(saved.Body,id))!=Plain(progress.Html))throw new Exception("Reference save mixed snapshot text into body");
                        var citationHistory=await ReadHistory(id);var citations=ProgressCitationsForDay(id,first,citationHistory);if(!citations.Any(item=>item.Date==selectedDay && Plain(item.Html).Contains("本日更正")))throw new Exception("Referenced source did not expose citing progress");
                        day.Value=DateTime.Today.AddDays(-1);await dateSwitchTask;day.Value=DateTime.Today;await dateSwitchTask;if(references.Count!=2 || Plain(progress.Html)!="本日更正：以新结论为准")throw new Exception("Saved references failed date roundtrip");
                        if(!progress.SimulateUserHtmlForTest(ProgressTextHtml("本日更正：再次确认")))throw new Exception("Progress editor was not ready for ordinary edit");await write(true);if(references.Count!=2)throw new Exception("Ordinary edit lost references");
                        using(var bitmap=new Bitmap(dialog.Width,dialog.Height)){dialog.DrawToBitmap(bitmap,new Rectangle(Point.Empty,dialog.Size));bitmap.Save(Path.Combine(data,"floating-progress-references-test.png"));}
                        dialog.Size=dialog.MinimumSize;dialog.PerformLayout();if(progress.Height<60 || referenceList.Height<35 || referenceActions.Bottom>referenceLayout.ClientSize.Height+2)throw new Exception("Reference controls overflow minimum dialog size: progress="+progress.Height+", list="+referenceList.Height+", actionsBottom="+referenceActions.Bottom+", clientHeight="+referenceLayout.ClientSize.Height);
                        using(var bitmap=new Bitmap(dialog.Width,dialog.Height)){dialog.DrawToBitmap(bitmap,new Rectangle(Point.Empty,dialog.Size));bitmap.Save(Path.Combine(data,"floating-progress-references-small-test.png"));}
                        await ShowReferenceSnapshot(references[0],dialog,true);
                        referenceList.SelectedIndex=0;removeReference.PerformClick();await write(false);var retained=SplitProgressReferences((string)(await ReadHistory(id)).First(note=>Convert.ToInt64(note["id"])==commentId)["comment"],id);if(retained.References.Count!=1)throw new Exception("Removed reference was not auto saved");
                        if(!progress.SimulateUserHtmlForTest(ProgressTextHtml("未保存内容验收")))throw new Exception("Progress editor was not ready for discard input");cacheSelectedDay();if(!HasDraftCache("progress",id,selectedDay))throw new Exception("Progress discard test could not create a draft cache");discardTaskEditorChanges();if(drafts.Count!=0 || descriptionDirty() || progressDirty() || HasDraftCache("progress",id,selectedDay))throw new Exception("Discarding task editor changes left dirty state or a draft cache");
                    } catch(Exception e){verificationError=e;}finally{drafts.Clear();dialog.Close();}
                };
                bool closeAfterSave=false,closeAfterSwitch=false;
                Func<Task<bool>> saveAllDrafts=async delegate {
                    if(savingDrafts || switchingDay || loadingDay || preparingProgressSave || submitting)return false;
                    savingDrafts=true;day.Enabled=save.Enabled=false;
                    try {
                        if(!await progress.FinishPaste(feedback))return false;
                        stash();
                        foreach(string dateKey in drafts.Keys.OrderBy(value=>value).ToList()) {
                            if(selectedDay!=dateKey) {
                                day.Value=DateTime.ParseExact(dateKey,"yyyy-MM-dd",System.Globalization.CultureInfo.InvariantCulture);
                                await loadDay(null,false);
                            }
                            if(dialog.IsDisposed || selectedDay!=dateKey || !await write(false))return false;
                        }
                        // Title and description remain editable while progress
                        // saves await the server. Never close over a later edit.
                        stash();
                        if(taskName.Saving || descriptionSaving || taskName.Dirty || descriptionDirty() || drafts.Count!=0) {
                            feedback.Text="保存期间有新的修改，请确认后再次保存。";
                            return false;
                        }
                        return true;
                    } catch(Exception error) {
                        restoreSelectedDay();
                        if(!dialog.IsDisposed)feedback.Text="进展未能全部保存，草稿已保留。"+FloatingSaveFailure(error);
                        return false;
                    } finally {
                        savingDrafts=false;
                        if(!dialog.IsDisposed)day.Enabled=save.Enabled=true;
                    }
                };
                dialog.FormClosing+=async delegate(object sender,FormClosingEventArgs e){
                    if(taskDeleted || closeAfterSave || verify)return;
                    if(savingDrafts || preparingProgressSave || submitting || descriptionSaving || taskName.Saving){e.Cancel=true;return;}
                    if(switchingDay || loadingDay) {
                        e.Cancel=true;
                        if(closeAfterSwitch)return;
                        closeAfterSwitch=true;
                        await dateSwitchTask;
                        closeAfterSwitch=false;
                        if(!dialog.IsDisposed)FloatingUi.Post(dialog,new Action(dialog.Close));
                        return;
                    }
                    stash();bool unsavedDescription=descriptionDirty(),unsavedName=taskName.Dirty;if(drafts.Count==0 && !unsavedDescription && !unsavedName){DeleteDraftCache("progress",id,selectedDay);return;}
                    var unsavedParts=new List<string>();if(unsavedName)unsavedParts.Add("任务名");if(unsavedDescription)unsavedParts.Add("任务描述");if(drafts.Count>0)unsavedParts.Add(drafts.Count+" 个日期的进展");string unsavedText=String.Join("和",unsavedParts);
                    var choice=MessageBox.Show(dialog,unsavedText+"尚未保存。是否保存后关闭？\r\n\r\n选择“不保存”会丢弃草稿，下次打开显示最近一次正式保存的内容。","任务编辑",MessageBoxButtons.YesNoCancel,MessageBoxIcon.Question);
                    if(choice==DialogResult.Cancel){e.Cancel=true;return;}
                    if(choice==DialogResult.No){discardTaskEditorChanges();return;}
                    e.Cancel=true;autoTimer.Stop();
                    bool nameSaved=!unsavedName || await taskName.Save();
                    bool descriptionSaved=nameSaved && (!unsavedDescription || await writeDescription());
                    if(descriptionSaved && await saveAllDrafts()){closeAfterSave=true;dialog.Close();}
                    else {feedback.Text="窗口已保留，请检查后重试。"+feedback.Text;autoTimer.Start();}
                };
                using(var updateRegistration=RegisterUnsavedUpdateEditor("任务名、任务描述或每日进展编辑窗口",delegate{if(loadingDay || switchingDay || savingDrafts)return true;stash();return taskName.Dirty || drafts.Count>0 || descriptionDirty();},async delegate{if(loadingDay || switchingDay || savingDrafts || preparingProgressSave || submitting || descriptionSaving || taskName.Saving)return false;stash();bool nameSaved=!taskName.Dirty || await taskName.Save();bool descriptionSaved=nameSaved && (!descriptionDirty() || await writeDescription());return descriptionSaved && await saveAllDrafts();},discardTaskEditorChanges,
                    ()=>loadingDay || switchingDay || savingDrafts || preparingProgressSave || submitting || descriptionSaving || taskName.Saving))
                try{editorEntry.Attach(dialog);await ShowEditorWindowAsync(dialog,this);if(verificationError!=null)throw verificationError;}finally{autoTimer.Stop();autoTimer.Dispose();}
                if(taskDeleted){await LoadTasks();status.Text="任务已删除，可按 Ctrl+Z 撤销。";}
            }
        }catch(Exception e){if(verify)throw;Error(e);}finally{editorEntry.Dispose();}
    }
    const string TaskDepthMessage = "任务最多支持 5 级（顶层任务为第 1 级），无法继续添加子任务。";
    async Task<int> TaskHierarchySpan(long id, int level = 1) {
        if(level >= 5) return 1;
        var task = await Api("GET", "/tasks/" + id, null);
        var relations = task["related_tasks"] as Dictionary<string,object>;
        int span = 1;
        if(relations != null && relations.ContainsKey("parenttask")) foreach(Dictionary<string,object> parent in (IEnumerable)relations["parenttask"]) {
            span = Math.Max(span, 1 + await TaskHierarchySpan(Convert.ToInt64(parent["id"]), level + 1));
            if(span >= 6-level) break;
        }
        return span;
    }
    static long CreatedTaskId(Dictionary<string,object> response) {
        object value;long id;
        if(response==null || !response.TryGetValue("id",out value) || !Int64.TryParse(Convert.ToString(value),out id) || id<=0)
            throw new InvalidOperationException("本机服务没有返回新任务编号，无法确认创建结果。");
        return id;
    }
    async Task<long> CreateSubtask(long parentId, long projectId, string title, long existingId = 0, int priority = -1, string requestKey = null, string description = "") {
        using(BeginUndoGroup(requestKey)) {
            if(existingId>0) {
                await Api("POST", "/tasks/" + parentId + "/relations", new { other_task_id = existingId, relation_kind = "subtask" });
                return existingId;
            }
            int selectedPriority=priority<0?defaultPriority:priority;
            var child=await Api("POST","/projects/"+projectId+"/tasks",new {
                title=title,priority=ApiPriority(selectedPriority),parent_task_id=parentId,
                description=String.IsNullOrWhiteSpace(description)?"":FloatingClipboard.TextHtml(description)
            },idempotencyKey:requestKey??Guid.NewGuid().ToString());
            return CreatedTaskId(child);
        }
    }
    async Task ShowSubtasks(bool verify=false) {
        if(busy || closing) return;
        if(tasks.SelectedNode == null || !(tasks.SelectedNode.Tag is long)) { status.Text = "请先选中一个父事项。"; return; }
        long parentId = Convert.ToInt64(tasks.SelectedNode.Tag);
        SetBusy(true); timer.Stop();
        try {
            var parent = await Api("GET", "/tasks/" + parentId, null);
            long projectId = Convert.ToInt64(parent["project_id"]);
            bool changed=false;
            using(var dialog = DpiDialog(new Form { Text = "子任务 · " + (string)parent["title"], Size = new Size(680, 470), MinimumSize = new Size(570, 360), Font = Font, TopMost = TopMost, StartPosition = FormStartPosition.CenterParent, ShowInTaskbar = false, Padding = new Padding(8) })) {
                var list = new ListView { Dock = DockStyle.Right, Width = 210, View = View.Details, CheckBoxes = true, FullRowSelect = true, MultiSelect = false, HideSelection = false, HeaderStyle = ColumnHeaderStyle.Nonclickable, AccessibleName = "已有子任务", TabIndex = 3 };
                var column = list.Columns.Add("已有子任务（选中后可改名）", 200);
                list.ClientSizeChanged += delegate { column.Width = Math.Max(1, list.ClientSize.Width); };
                var title = new TextBox { Dock = DockStyle.Fill, MaxLength = 250, AccessibleName = "新子任务名称" };
                var priority = new ComboBox { Dock = DockStyle.Fill, DropDownStyle = ComboBoxStyle.DropDownList, AccessibleName = "新子任务优先级" };InitializePriorityChoice(priority,defaultPriority);
                var feedback = new Label { Dock = DockStyle.Bottom, Height = 46, AutoEllipsis = true, UseMnemonic = false, Text = "子任务独立完成；在主列表中选择它可记录每日进展。" };
                var add = new Button { Text = "添加子任务", Dock = DockStyle.Fill, Width = 95 };
                var row = TaskCreationRow(title,priority,"新子任务名称",add);row.Dock=DockStyle.Top;row.Height=70;row.TabIndex=0;
                var renameTitle = new TextBox { Dock = DockStyle.Fill, MaxLength = 250, AccessibleName = "修改子任务名称" };
                var rename = new Button { Text = "保存名称", Dock = DockStyle.Fill, Enabled = false, Width = 95 };
                var renameRow = TextFieldRow(renameTitle,"修改选中子任务名称",rename);renameRow.Dock=DockStyle.Top;renameRow.Height=58;renameRow.TabIndex=2;
                var descriptionLabel = new Label { Text = "任务描述（选填，随新子任务保存）", Dock = DockStyle.Top, Height = 25, TextAlign = ContentAlignment.MiddleLeft };
                var description = new TextBox {
                    Dock = DockStyle.Fill, Multiline = true, AcceptsReturn = true, ScrollBars = ScrollBars.Vertical,
                    MaxLength = 0, AccessibleName = "任务描述", AccessibleDescription = "新子任务的描述，可换行，随添加子任务一起保存", TabIndex = 1
                };
                var fields = new Panel { Dock = DockStyle.Fill, Padding = new Padding(0,0,6,0), TabIndex = 0 };
                fields.Controls.Add(description); fields.Controls.Add(descriptionLabel); fields.Controls.Add(renameRow); fields.Controls.Add(row);
                dialog.Controls.Add(fields); dialog.Controls.Add(list); dialog.Controls.Add(feedback);
                bool loading=false, writing=false;
                string requestKey=null, submittedTitle=null, submittedDescription=null;
                int submittedPriority=-1;
                Action<Dictionary<string,object>> showChildren = current => {
                    loading=true;
                    list.BeginUpdate();
                    try {
                        list.Items.Clear();
                        object value, children;
                        var relations=current.TryGetValue("related_tasks",out value)?value as Dictionary<string,object>:null;
                        if(relations!=null && relations.TryGetValue("subtask",out children) && children is IEnumerable)
                            foreach(Dictionary<string,object> child in (IEnumerable)children)
                                list.Items.Add(new ListViewItem((string)child["title"]) {Tag=Convert.ToInt64(child["id"]),Checked=Convert.ToBoolean(child["done"])});
                    } finally {list.EndUpdate();loading=false;}
                    list.Visible=list.Items.Count>0;
                };
                Func<string,Task> reload = async success => {
                    feedback.Text=success;
                    try {
                        var current=await Api("GET","/tasks/"+parentId,null);
                        projectId=Convert.ToInt64(current["project_id"]);
                        showChildren(current);
                    } catch(Exception error) {feedback.Text=success+" 列表刷新失败。"+FloatingRefreshFailure(error);}
                };
                var bulk=AddBulkButton(row,async delegate{
                    if(writing)return;
                    writing=true;
                    try {
                        if(await ShowBulkTasks(dialog,projectId,parentId,priority.SelectedIndex,(string)parent["title"])) {
                            changed=true;
                            await reload("批量任务已导入。");
                        }
                    } catch(Exception error) {feedback.Text=FloatingSaveFailure(error);}
                    finally {writing=false;}
                });
                list.SelectedIndexChanged += delegate {
                    if(writing) return;
                    rename.Enabled = list.SelectedItems.Count > 0;
                    renameTitle.Text = rename.Enabled ? list.SelectedItems[0].Text : "";
                };
                rename.Click += async delegate {
                    if(writing || list.SelectedItems.Count == 0 || String.IsNullOrWhiteSpace(renameTitle.Text)) return;
                    var selectedChild=list.SelectedItems[0];
                    long childId=Convert.ToInt64(selectedChild.Tag);
                    writing = true; rename.Enabled = false; renameTitle.Enabled = false; list.Enabled = false;
                    try {
                        selectedChild.Text=await SaveTaskName(childId,selectedChild.Text,renameTitle.Text.Trim());
                        changed=true;renameTitle.Clear(); await reload("子任务名称已保存。");
                    } catch(Exception error) {feedback.Text="子任务名称未保存："+FloatingSaveFailure(error);}
                    finally { writing = false; renameTitle.Enabled = true; list.Enabled = true; rename.Enabled = list.SelectedItems.Count > 0; }
                };
                renameTitle.KeyDown += delegate(object sender, KeyEventArgs e) { if(e.KeyCode == Keys.Enter) { e.SuppressKeyPress = true; rename.PerformClick(); } };
                add.Click += async delegate {
                    string name=title.Text.Trim();
                    if(writing || name.Length==0)return;
                    int selectedPriority=priority.SelectedIndex;
                    string details=description.Text;
                    if(requestKey==null || submittedTitle!=name || submittedPriority!=selectedPriority || submittedDescription!=details) {
                        requestKey=Guid.NewGuid().ToString();
                        submittedTitle=name;
                        submittedDescription=details;
                        submittedPriority=selectedPriority;
                    }
                    writing=true;add.Enabled=false;bulk.Enabled=false;title.Enabled=false;priority.Enabled=false;description.Enabled=false;
                    try {
                        long childId;
                        try {
                            using(BeginFloatingSave())childId=await CreateSubtask(parentId,projectId,name,priority:selectedPriority,requestKey:requestKey,description:details);
                        } catch(Exception error) {
                            feedback.Text=FloatingSaveFailure(error);
                            return;
                        }
                        changed=true;requestKey=null;
                        title.Clear();description.Clear();priority.SelectedIndex=defaultPriority;
                        if(!list.Items.Cast<ListViewItem>().Any(item=>Convert.ToInt64(item.Tag)==childId))
                            list.Items.Add(new ListViewItem(name){Tag=childId});
                        list.Visible=true;
                        feedback.Text="子任务已添加。可独立勾选完成。";
                    } finally {
                        writing=false;add.Enabled=true;bulk.Enabled=true;title.Enabled=true;priority.Enabled=true;description.Enabled=true;
                    }
                };
                title.KeyDown += delegate(object sender, KeyEventArgs e) { if(e.KeyCode == Keys.Enter) { e.SuppressKeyPress = true; add.PerformClick(); } };
                list.ItemCheck += delegate(object sender, ItemCheckEventArgs e) {
                    if(loading) return;
                    bool done = e.NewValue == CheckState.Checked; long id = Convert.ToInt64(list.Items[e.Index].Tag); e.NewValue = e.CurrentValue;
                    if(writing) return;
                    writing = true;
                    FloatingUi.Post(dialog,new Action(async delegate {
                        try {
                            await Api("PATCH","/tasks/"+id,new {done=done});
                            changed=true;RememberTaskCompletion(id,done);
                            await reload("子任务状态已保存。");
                        }
                        catch { feedback.Text = "状态未保存，请重试。"; }
                        finally { writing = false; }
                    }));
                };
                dialog.FormClosing += delegate(object sender, FormClosingEventArgs e) { if(writing) e.Cancel = true; };
                Exception verificationError=null;
                if(verify)dialog.Shown+=delegate {
                    try {
                        if(priority.SelectedIndex!=defaultPriority || priority.AccessibleName!="新子任务优先级" || !row.Controls.OfType<Label>().Any(value=>value.Text=="优先级"))throw new Exception("Subtask priority selector missing or has the wrong default");
                        using(var bitmap=new Bitmap(dialog.Width,dialog.Height)){dialog.DrawToBitmap(bitmap,new Rectangle(Point.Empty,dialog.Size));bitmap.Save(Path.Combine(data,"floating-new-subtask-priority-test.png"));}
                    }catch(Exception e){verificationError=e;}finally{dialog.Close();}
                };
                showChildren(parent);dialog.ShowDialog(this);if(verificationError!=null)throw verificationError;
            }
            if(changed) {
                try {await LoadTasks();}
                catch(Exception error) {status.Text="子任务列表刷新失败。"+FloatingRefreshFailure(error);}
            }
        } catch(Exception e) { Error(e); }
        finally { SetBusy(false); timer.Start(); }
    }
    async Task Complete(long id, bool done = true) {
        if(busy || closing) return; SetBusy(true);
        try { await Api("PATCH", "/tasks/" + id, new { done = done }); RememberTaskCompletion(id,done); await LoadTasks(); }
        catch(Exception e) { Error(e); } finally { SetBusy(false); }
    }
    async Task CompleteOutstanding(OutstandingLeaf leaf,bool done) {
        if(busy || closing || leaf==null)return;SetBusy(true);timer.Stop();
        bool saved=false;
        try {
            SharedList current;
            using(BeginFloatingSave())current=await UpdateOutstandingState(leaf.TaskId,leaf.Id,done,null,leaf);
            saved=true;
            if(filterDataReady && taskCache.ContainsKey(leaf.TaskId))filterSharedLists[leaf.TaskId]=current;
            if(!await LoadTasks(false,true))SignalAutoRefreshChange();
        } catch(Exception error) {
            if(saved) {
                SignalAutoRefreshChange();
                Error(error,"遗留事项状态已保存，列表刷新失败。点击查看详情。");
            } else {
                var feedback=new Exception(FloatingSaveFailure(error),error);
                string message=error is TimeoutException || error is OperationCanceledException
                    ? "未能确认遗留事项状态，请刷新后查看。点击查看详情。"
                    : "遗留事项状态未保存。点击查看详情。";
                Error(feedback,message);
            }
        } finally {
            SetBusy(false);
            if(!closing)timer.Start();
        }
    }
    string lastError = "";
    void ShowErrorDetails() {
        if(String.IsNullOrEmpty(lastError)) return;
        using(var dialog = DpiDialog(new Form { Text = "TaskTrace · 错误详情（可复制）", Width = 740, Height = 480, Font = Font, StartPosition = FormStartPosition.CenterParent, ShowInTaskbar = false })) {
            var layout=new TableLayoutPanel {Dock=DockStyle.Fill,Padding=new Padding(12),ColumnCount=1,RowCount=2};
            layout.RowStyles.Add(new RowStyle(SizeType.Absolute,28));layout.RowStyles.Add(new RowStyle(SizeType.Percent,100));
            layout.Controls.Add(new Label {Text="错误详情（可选择并复制）",Dock=DockStyle.Fill,TextAlign=ContentAlignment.BottomLeft});
            layout.Controls.Add(new TextBox { Multiline = true, ReadOnly = true, ScrollBars = ScrollBars.Both, WordWrap = false, Dock = DockStyle.Fill, Text = lastError, AccessibleName="错误详情", AccessibleDescription="错误详情（可选择并复制）" });
            dialog.Controls.Add(layout);
            dialog.ShowDialog(this);
        }
    }
    DateTime lastRuntimeErrorNotice;
    void ReportRuntimeError(Exception error) {
        Error(error);
        if(DateTime.UtcNow-lastRuntimeErrorNotice<TimeSpan.FromSeconds(30))return;
        lastRuntimeErrorNotice=DateTime.UtcNow;
        tray.ShowBalloonTip(10000,"TaskTrace · 操作未完成","发生异常，编辑窗口和未保存内容仍保留。请重试；详情见数据目录 TaskTrace-crash.log。",ToolTipIcon.Warning);
    }
    void Error(Exception e) { Error(e,"操作失败，点击此处查看完整错误详情。"); }
    void Error(Exception e,string statusMessage) {
        if(closing || IsDisposed || Disposing) return;
        lastError = System.Text.RegularExpressions.Regex.Replace(e.ToString(), "#tasktrace-local=\\S+", "#tasktrace-local=[redacted]");
        for(Exception inner = e; inner != null; inner = inner.InnerException) {
            var windowsError = inner as System.ComponentModel.Win32Exception;
            if(windowsError != null) lastError += "\r\nWindows error code: " + windowsError.NativeErrorCode;
        }
        lastError = "Windows: " + Environment.OSVersion + "\r\n" + lastError;
        try {
            string file = Path.Combine(data, "TaskTrace-window-error.log");
            File.WriteAllText(file, DateTime.Now.ToString("o") + "\r\n" + lastError);
            lastError += "\r\n\r\n错误日志：" + file;
        } catch { }
        status.ForeColor = Color.FromArgb(170, 35, 35);
        status.Text = statusMessage; UpdateSimpleModeState();
    }
    void HideToTray() {
        SaveSimpleMode(); SaveBounds(); hoverTimer.Stop(); progressTip.Hide(tasks);
        restoreSimple.Visible = false; Hide();
    }
    void RestoreWindow() {
        Show();
        WindowState = FormWindowState.Normal;
        RestoreFromEdge(false);
        Activate();
        UpdateSimpleModeState();
        if(!simpleMode)RefreshFullLayout();
        RefreshFloatingViewport();
    }
    bool fittingFoldedToolbar;
    void FitFoldedToolbar() {
        if(!collapsed || simpleMode || simpleLayout || fittingFoldedToolbar || closing || toolbar==null || WindowState!=FormWindowState.Normal)return;
        fittingFoldedToolbar=true;
        try {
            int height=SizeFromClientSize(new Size(ClientSize.Width,toolbar.Height)).Height;
            MinimumSize=new Size(350,height);
            if(Height!=height)Height=height;
        }finally{fittingFoldedToolbar=false;}
    }
    void ToggleFold() {
        if(!collapsed) {
            expandedHeight=Height;collapsed=true;content.Visible=false;
            toolbar.PerformLayout();FitFoldedToolbar();
        }else {
            collapsed=false;content.Visible=true;MinimumSize=new Size(350,420);Height=expandedHeight;
        }
    }
    void LoadAutoSaveSettings() {
        try {
            var settings = ReadObject(File.ReadAllText(Path.Combine(data, "autosave.json")));
            autoSaveEnabled = Convert.ToBoolean(settings["enabled"]);
            autoSaveSeconds = Math.Max(5, Math.Min(3600, Convert.ToInt32(settings["seconds"])));
            if(settings.ContainsKey("default_priority"))defaultPriority=Math.Max(0,Math.Min(9,Convert.ToInt32(settings["default_priority"])));
            if(settings.ContainsKey("completed_gray"))grayCompleted=Convert.ToBoolean(settings["completed_gray"]);
            if(settings.ContainsKey("completed_strikeout"))strikeCompleted=Convert.ToBoolean(settings["completed_strikeout"]);
            if(settings.ContainsKey("completed_hide_delay_minutes"))completedHideDelayMinutes=Math.Max(0,Math.Min(525600,Convert.ToInt32(settings["completed_hide_delay_minutes"])));
        } catch { }
    }
    const string WindowsRunKey = @"Software\Microsoft\Windows\CurrentVersion\Run";
    const string WindowsRunValue = "TaskTrace";
    string StartWithWindowsCommand() { return "\"" + Path.GetFullPath(Path.Combine(root, "TaskTrace.exe")) + "\""; }
    bool IsStartWithWindowsEnabled() {
        try { using(var key=Microsoft.Win32.Registry.CurrentUser.OpenSubKey(WindowsRunKey,false))return key!=null && key.GetValue(WindowsRunValue,null) is string; }
        catch { return false; }
    }
    void SetStartWithWindows(bool enabled) {
        using(var key=Microsoft.Win32.Registry.CurrentUser.CreateSubKey(WindowsRunKey)) {
            if(key==null)throw new InvalidOperationException("无法打开当前用户的开机启动设置。");
            if(enabled)key.SetValue(WindowsRunValue,StartWithWindowsCommand(),Microsoft.Win32.RegistryValueKind.String);
            else key.DeleteValue(WindowsRunValue,false);
        }
        RefreshStartWithWindowsMenu();
    }
    void RefreshStartWithWindowsMenu() {
        if(startWithWindowsMenu==null)return;
        updatingStartWithWindowsMenu=true;startWithWindowsMenu.Checked=IsStartWithWindowsEnabled();updatingStartWithWindowsMenu=false;
    }
    void InitializeStartWithWindows(ContextMenuStrip menu) {
        bool enabled=IsStartWithWindowsEnabled();
        if(enabled)try {SetStartWithWindows(true);} catch { }
        startWithWindowsMenu=new ToolStripMenuItem("开机启动"){CheckOnClick=true,Checked=enabled};
        startWithWindowsMenu.CheckedChanged+=delegate {
            if(updatingStartWithWindowsMenu)return;
            try {SetStartWithWindows(startWithWindowsMenu.Checked);status.Text=startWithWindowsMenu.Checked?"已启用开机启动。":"已关闭开机启动。";}
            catch(Exception e){RefreshStartWithWindowsMenu();MessageBox.Show(this,e.Message,"开机启动设置失败",MessageBoxButtons.OK,MessageBoxIcon.Error);}
        };
        menu.Items.Add(startWithWindowsMenu);
        menu.Opening+=delegate {RefreshStartWithWindowsMenu();};
    }
    void ShowAutoSaveSettings(bool verify=false) {
        using(var settings = DpiDialog(new Form { Text = "设置", ClientSize = new Size(470, 625), FormBorderStyle = FormBorderStyle.FixedDialog, MaximizeBox = false, MinimizeBox = false, StartPosition = FormStartPosition.CenterParent, Font = Font, TopMost = TopMost, ShowInTaskbar = false })) {
            var enabled = new CheckBox { Text = "启用每日进展自动保存", Checked = autoSaveEnabled, Location = new Point(18, 18), AutoSize = true };
            var keepOnTop = new CheckBox { Text = "悬浮窗置顶", Checked = pin.Checked, Location = new Point(320, 18), AutoSize = true, AccessibleName = "悬浮窗置顶" };
            var label = new Label { Text = "检查间隔（秒）", Location = new Point(18, 55), AutoSize = true };
            var seconds = new NumericUpDown { Minimum = 5, Maximum = 3600, Value = autoSaveSeconds, Location = new Point(155, 52), Width = 100 };
            var help = new Label { Text = "仅内容变化时保存；编辑期间更新同一条进展。\n设置保存在本机目录，网页设置需在网页中配置。", Location = new Point(18, 92), Size = new Size(430, 48) };
            var priorityLabel = new Label { Text = "默认新增任务优先级（0 最高，9 最低）", Location = new Point(18, 150), AutoSize = true };
            var priority = new NumericUpDown { Minimum = 0, Maximum = 9, Value = defaultPriority, Location = new Point(320, 147), Width = 55, AccessibleName = "默认新增任务优先级" };
            var visibleLabel = new Label { Text = "悬浮窗展示哪些优先级（可多选）", Location = new Point(18, 190), AutoSize = true };
            var visibleChoices = new CheckedListBox { Location = new Point(18, 216), Size = new Size(286, 96), MultiColumn = true, ColumnWidth = 92, CheckOnClick = true, IntegralHeight = false, AccessibleName = "悬浮窗展示优先级" };
            for(int number=0;number<=9;number++)visibleChoices.Items.Add("P"+number+(number==0?"（最高）":number==9?"（最低）":""),visiblePriorities.Contains(number));
            var selectAll = new Button { Text = "全选", Location = new Point(320, 216), Size = new Size(110, 30) };
            var selectNone = new Button { Text = "全不选", Location = new Point(320, 254), Size = new Size(110, 30) };
            selectAll.Click += delegate {for(int index=0;index<visibleChoices.Items.Count;index++)visibleChoices.SetItemChecked(index,true);};
            selectNone.Click += delegate {for(int index=0;index<visibleChoices.Items.Count;index++)visibleChoices.SetItemChecked(index,false);};
            var completedLabel = new Label { Text = "完成事项显示（同时作用于任务和遗留事项）", Location = new Point(18, 326), AutoSize = true };
            var completedGray = new CheckBox { Text = "完成后字体变灰", Checked = grayCompleted, Location = new Point(18, 354), AutoSize = true, AccessibleName = "完成后字体变灰" };
            var completedStrike = new CheckBox { Text = "完成后添加删除线", Checked = strikeCompleted, Location = new Point(190, 354), AutoSize = true, AccessibleName = "完成后添加删除线" };
            var hideDelayLabel = new Label { Text = "本次刚勾选完成的条目延迟隐藏", Location = new Point(18, 390), AutoSize = true };
            var hideDelay = new NumericUpDown { Minimum = 0, Maximum = 525600, Value = completedHideDelayMinutes, Location = new Point(18, 418), Width = 100, AccessibleName = "完成后延迟隐藏分钟数" };
            var hideDelayUnit = new Label { Text = "分钟（仅本次切换，0 为立即隐藏）", Location = new Point(128, 422), AutoSize = true };
            var apply = new Button { Text = "保存设置", Location = new Point(320, 416), Size = new Size(110, 32) };
            var startWithWindows = new CheckBox { Text = "Windows 登录后自动启动 TaskTrace（默认关闭）", Checked = IsStartWithWindowsEnabled(), Location = new Point(18, 462), AutoSize = true, AccessibleName = "开机启动" };
            settings.AcceptButton=apply;
            apply.Click += async delegate {
                try {
                    File.WriteAllText(Path.Combine(data, "autosave.json"), json.Serialize(new { enabled = enabled.Checked, seconds = (int)seconds.Value, default_priority = (int)priority.Value, completed_gray = completedGray.Checked, completed_strikeout = completedStrike.Checked, completed_hide_delay_minutes = (int)hideDelay.Value }));
                    autoSaveEnabled = enabled.Checked; autoSaveSeconds = (int)seconds.Value;defaultPriority=(int)priority.Value;entryPriority.SelectedIndex=defaultPriority;
                    grayCompleted=completedGray.Checked;strikeCompleted=completedStrike.Checked;completedHideDelayMinutes=(int)hideDelay.Value;tasks.StrikeCompleted=strikeCompleted;
                    pin.Checked=keepOnTop.Checked;
                    SetStartWithWindows(startWithWindows.Checked);
                    ChangePrioritySelection(Enumerable.Range(0,10).Where(index=>visibleChoices.GetItemChecked(index)));
                    await Reload();
                    settings.Close();
                } catch(Exception e) { MessageBox.Show(settings, "设置保存失败："+e.Message,"设置",MessageBoxButtons.OK,MessageBoxIcon.Error); }
            };
            var dataLabel = new Label { Text = "当前数据目录：" + data, Location = new Point(18, 495), Size = new Size(430, 48), AutoEllipsis = true };
            var chooseData = new Button { Text = "配置数据目录（重启生效）", Location = new Point(18, 568), Size = new Size(250, 32) };
            chooseData.Click += delegate {
                try { Process.Start(new ProcessStartInfo("powershell.exe", "-NoProfile -STA -ExecutionPolicy Bypass -File \"" + Path.Combine(root, "Configure-TaskTrace.ps1") + "\"") { UseShellExecute = false, CreateNoWindow = true }); }
                catch(Exception e) { MessageBox.Show(settings, e.Message); }
            };
            settings.Controls.AddRange(new Control[] { enabled, keepOnTop, label, seconds, help, priorityLabel, priority, visibleLabel, visibleChoices, selectAll, selectNone, completedLabel, completedGray, completedStrike, hideDelayLabel, hideDelay, hideDelayUnit, apply, startWithWindows, dataLabel, chooseData });
            Exception verificationError=null;
            if(verify)settings.Shown+=delegate {
                try {
                    if(keepOnTop.Checked!=pin.Checked || !settings.ClientRectangle.Contains(keepOnTop.Bounds))throw new Exception("Topmost setting is stale or clipped");
                    var checkedPriorities=new HashSet<int>(Enumerable.Range(0,10).Where(index=>visibleChoices.GetItemChecked(index)));
                    if((int)priority.Value!=defaultPriority || priority.AccessibleName!="默认新增任务优先级" || !priorityLabel.Text.Contains("0 最高，9 最低"))throw new Exception("Default priority setting is missing or incorrect");
                    if(visibleChoices.Items.Count!=10 || visibleChoices.AccessibleName!="悬浮窗展示优先级" || !checkedPriorities.SetEquals(visiblePriorities) || visibleChoices.Bottom>settings.ClientSize.Height || chooseData.Bottom>settings.ClientSize.Height)throw new Exception("Visible priority settings are missing, stale, or clipped");
                    if(completedGray.Checked!=grayCompleted || completedStrike.Checked!=strikeCompleted || (int)hideDelay.Value!=completedHideDelayMinutes)throw new Exception("Completed item presentation settings are stale");
                    if(completedGray.Bottom>settings.ClientSize.Height || completedStrike.Bottom>settings.ClientSize.Height || hideDelay.Bottom>settings.ClientSize.Height || apply.Bottom>settings.ClientSize.Height || startWithWindows.Bottom>settings.ClientSize.Height)throw new Exception("Completed item presentation settings are clipped");
                    if(startWithWindows.AccessibleName!="开机启动" || startWithWindows.Checked!=IsStartWithWindowsEnabled() || startWithWindowsMenu==null || startWithWindowsMenu.Checked!=IsStartWithWindowsEnabled())throw new Exception("Start-with-Windows settings are missing or out of sync");
                    selectNone.PerformClick();if(Enumerable.Range(0,10).Any(index=>visibleChoices.GetItemChecked(index)))throw new Exception("Select-none did not clear visible priorities");
                    selectAll.PerformClick();if(Enumerable.Range(0,10).Any(index=>!visibleChoices.GetItemChecked(index)))throw new Exception("Select-all did not restore visible priorities");
                    for(int index=0;index<10;index++)visibleChoices.SetItemChecked(index,visiblePriorities.Contains(index));
                    using(var bitmap=new Bitmap(settings.Width,settings.Height)){settings.DrawToBitmap(bitmap,new Rectangle(Point.Empty,settings.Size));bitmap.Save(Path.Combine(data,"floating-settings-priority-test.png"));}
                }catch(Exception e){verificationError=e;}finally{settings.Close();}
            };
            settings.ShowDialog(this);if(verificationError!=null)throw verificationError;
        }
    }
    void LoadBounds() {
        try {
            var saved = ReadObject(File.ReadAllText(Path.Combine(data, "floating-window.json")));
            if(saved.ContainsKey("topMost")){pin.Checked=Convert.ToBoolean(saved["topMost"]);TopMost=pin.Checked;}
            if(saved.ContainsKey("projectId")) preferredProjectId = Convert.ToInt64(saved["projectId"]);
            if(saved.ContainsKey("showCompleted")) showCompleted.Checked = Convert.ToBoolean(saved["showCompleted"]);
            if(saved.ContainsKey("displayStatuses") && saved["displayStatuses"] is IEnumerable) SetDisplayStatuses(((IEnumerable)saved["displayStatuses"]).Cast<object>().Select(Convert.ToString));
            if(saved.ContainsKey("displayTasks")) displayTasks = Convert.ToBoolean(saved["displayTasks"]);
            if(saved.ContainsKey("displayOutstanding")) displayOutstanding = Convert.ToBoolean(saved["displayOutstanding"]);
            if(saved.ContainsKey("singleLine")) singleLine.Checked = Convert.ToBoolean(saved["singleLine"]);
            if(saved.ContainsKey("edgeHide")) edgeHideEnabled = Convert.ToBoolean(saved["edgeHide"]);
            var bounds = new Rectangle(Convert.ToInt32(saved["x"]), Convert.ToInt32(saved["y"]), Math.Max(350, Convert.ToInt32(saved["width"])), Math.Max(300, Convert.ToInt32(saved["height"])));
            var area = Screen.FromRectangle(bounds).WorkingArea;
            Size = new Size(Math.Min(bounds.Width, area.Width), Math.Min(bounds.Height, area.Height));
            Location = new Point(Math.Max(area.Left, Math.Min(bounds.X, area.Right - Width)), Math.Max(area.Top, Math.Min(bounds.Y, area.Bottom - Height)));
        } catch { }
    }
    void SaveBounds() {
        try { var selectedProject = projects.SelectedItem as Project; if(selectedProject != null) preferredProjectId = selectedProject.Id; var b = simpleMode ? fullBounds : (edgeHidden ? edgeRestoreBounds : (WindowState == FormWindowState.Normal ? Bounds : RestoreBounds)); File.WriteAllText(Path.Combine(data, "floating-window.json"), json.Serialize(new { x = b.X, y = b.Y, width = b.Width, height = collapsed ? expandedHeight : b.Height, topMost = pin.Checked, showCompleted = showCompleted.Checked, displayStatuses = SelectedDisplayStatuses(), displayTasks, displayOutstanding, singleLine = singleLine.Checked, edgeHide = edgeHideEnabled, projectId = preferredProjectId })); } catch { }
    }
    async Task TestFlow() {
        try {
            if(Environment.GetEnvironmentVariable("TASKTRACE_FLOATING_SYNC_TEST")=="1") {
                await TestAutoRefresh();
                await TestBrowserSession();
                File.WriteAllText(Path.Combine(data,"floating-test.txt"),"PASS: focused floating synchronization tests");
                return;
            }
            if(Environment.GetEnvironmentVariable("TASKTRACE_FLOATING_LAYOUT_TEST")=="1") {
                TestTaskSurfaceLayout();await TestSimpleOutstandingDetails();
                File.WriteAllText(Path.Combine(data,"floating-test.txt"),"PASS: focused floating layout tests");
                return;
            }
            string settingsPath=Path.Combine(data,"autosave.json");string savedSettings=File.Exists(settingsPath)?File.ReadAllText(settingsPath):null;
            bool savedAutoEnabled=autoSaveEnabled,savedGrayCompleted=grayCompleted,savedStrikeCompleted=strikeCompleted;int savedAutoSeconds=autoSaveSeconds,savedDefaultPriority=defaultPriority,savedHideDelay=completedHideDelayMinutes;
            try {
                File.WriteAllText(settingsPath,json.Serialize(new{enabled=false,seconds=17,default_priority=4,completed_gray=false,completed_strikeout=true,completed_hide_delay_minutes=90}));LoadAutoSaveSettings();
                if(autoSaveEnabled || autoSaveSeconds!=17 || defaultPriority!=4 || grayCompleted || !strikeCompleted || completedHideDelayMinutes!=90)throw new Exception("Floating settings did not load");
            } finally {
                if(savedSettings==null){if(File.Exists(settingsPath))File.Delete(settingsPath);}else File.WriteAllText(settingsPath,savedSettings);
                autoSaveEnabled=savedAutoEnabled;autoSaveSeconds=savedAutoSeconds;defaultPriority=savedDefaultPriority;grayCompleted=savedGrayCompleted;strikeCompleted=savedStrikeCompleted;completedHideDelayMinutes=savedHideDelay;tasks.StrikeCompleted=strikeCompleted;entryPriority.SelectedIndex=defaultPriority;
            }
            Error(new Exception("Diagnostic test", new System.ComponentModel.Win32Exception(1155, "No default browser #tasktrace-local=TEST_PRIVATE_SESSION")));
            string diagnostic = File.ReadAllText(Path.Combine(data, "TaskTrace-window-error.log"));
            if(!diagnostic.Contains("Windows error code: 1155") || diagnostic.Contains("TEST_PRIVATE_SESSION") || !lastError.Contains("错误日志")) throw new Exception("Error diagnostics incomplete or leaked session");
            await Reload();
            if(projects.Items.Count == 0 || !TopMost || ShowInTaskbar || !tray.Visible) throw new Exception("Workspace, TopMost or tray-only startup failed");
            if(AutoScaleMode!=AutoScaleMode.Dpi || Font.SizeInPoints<9F || tasks.ItemHeight<28)throw new Exception("DPI-aware font scaling is not active");
            ShowAutoSaveSettings(true);
            TestEdgeHideBehavior();
            if(newTaskButton.Parent!=bottomActions || !newTaskButton.Visible || addRow.Visible)throw new Exception("Bottom new-item button entry point missing");
            newTaskButton.PerformClick();
            if(!addRow.Visible || entry.AccessibleDescription!="新事项名称" || entryPriority.SelectedIndex!=defaultPriority || entryPriority.AccessibleDescription!="0 最高，9 最低" || search.AccessibleDescription!="筛选事项" || !entry.Parent.Controls.OfType<Label>().Any(label=>label.Visible && label.Text=="新事项名称") || !entryPriority.Parent.Controls.OfType<Label>().Any(label=>label.Visible && label.Text=="优先级") || (searchCountLabel==null || !searchCountLabel.Text.EndsWith("项"))) throw new Exception("Labeled task fields or default priority missing");
            TestResponsiveFullLayout();ShowNewTaskEditor();
            entry.Text = "悬浮窗验收 " + DateTime.Now.Ticks; string createdTitle = entry.Text; await AddTask();
            if(addRow.Visible)throw new Exception("New task editor stayed open after creation");
            if(tasks.Nodes.Count == 0 || !tasks.Nodes[0].Text.EndsWith(createdTitle)) throw new Exception("Task creation failed");
            long id = Convert.ToInt64(tasks.Nodes[0].Tag);
            var createdTask=await Api("GET","/tasks/"+id,null);
            if(PriorityNumber(createdTask)!=defaultPriority)throw new Exception("New task did not use the configured default priority");
            if(TaskStatusValue(createdTask)!="to-do")throw new Exception("New task did not default to to-do");
            await Api("PATCH","/tasks/"+id,new{status="hold"});await LoadTasks();var heldTask=await Api("GET","/tasks/"+id,null);
            if(TaskStatusValue(heldTask)!="hold" || Convert.ToBoolean(heldTask["done"]) || !tasks.Nodes.Find(id.ToString(),true).First().Text.Contains("[暂停]"))throw new Exception("Hold status was not persisted or displayed");
            await Api("PATCH","/tasks/"+id,new{status="doing"});await LoadTasks();var doingTask=await Api("GET","/tasks/"+id,null);
            if(TaskStatusValue(doingTask)!="doing" || Convert.ToBoolean(doingTask["done"]))throw new Exception("Doing status was not persisted");
            tasks.SelectedNode=tasks.Nodes.Find(id.ToString(),true).First();await ShowSubtasks(true);
            tasks.Nodes[0].EnsureVisible();tasks.Refresh();taskSurface.Rebuild(true);var completionBounds=taskSurface.CheckBounds(tasks.Nodes[0]);
            if(completionBounds.IsEmpty)throw new Exception("Task completion box is not visible");
            taskSurface.TestClick(completionBounds,1);
            bool clickCompleted=false;
            for(int attempt=0;attempt<40;attempt++){await Task.Delay(50);if(Convert.ToBoolean((await Api("GET","/tasks/"+id,null))["done"])){clickCompleted=true;break;}}
            if(!clickCompleted)throw new Exception("Task completion box click did not persist");
            var completedTask=await Api("GET","/tasks/"+id,null);if(TaskStatusValue(completedTask)!="done")throw new Exception("Completion did not sync task status");
            while(busy)await Task.Delay(20);await Complete(id,false);
            var reopenedTask=await Api("GET","/tasks/"+id,null);if(Convert.ToBoolean(reopenedTask["done"]) || TaskStatusValue(reopenedTask)!="to-do")throw new Exception("Task did not reopen as to-do after completion click test");
            await Api("PATCH", "/tasks/" + id, new { description = "保留已有进展" });
            await SaveProgress(id, DateTime.Today, "已完成接口联调 <检查>", "明天补充图片");
            var testPictures = new List<PastedImage>();
            using(var bitmap = new Bitmap(24, 24)) using(var stream = new MemoryStream()) { bitmap.Save(stream, System.Drawing.Imaging.ImageFormat.Png); testPictures.Add(new PastedImage { Bytes = stream.ToArray() }); testPictures.Add(new PastedImage { Bytes = stream.ToArray() }); }
            long dailyId = await SaveProgress(id, DateTime.Today, "追加今日进展", "", testPictures);
            long updatedDailyId = await SaveProgress(id, DateTime.Today, "追加今日进展，自动保存更新", "", testPictures, dailyId);
            if(updatedDailyId != dailyId) throw new Exception("Auto-save duplicated the progress record");
            if(testPictures[0].Id <= 0 || testPictures[1].Id <= 0 || testPictures[0].Id == testPictures[1].Id) throw new Exception("Pasted image upload failed");
            var history = await Api("GET", "/tasks/" + id + "/comments?order_by=desc", null);
            if(Convert.ToInt32(history["total"]) != 2 || !json.Serialize(history).Contains("每日进展")) throw new Exception("Daily progress history failed");
            long childId = await CreateSubtask(id, Convert.ToInt64((await Api("GET", "/tasks/" + id, null))["project_id"]), "子任务验收");
            if(PriorityNumber(await Api("GET","/tasks/"+childId,null))!=defaultPriority)throw new Exception("New subtask did not use the configured default priority");
            await Api("PATCH", "/tasks/" + childId, new { title = "子任务验收改名" });
            var renamedChild = await Api("GET", "/tasks/" + childId, null);
            if((string)renamedChild["title"] != "子任务验收改名") throw new Exception("Subtask rename not persisted");
            var parentWithChild = await Api("GET", "/tasks/" + id, null);
            if(!json.Serialize(parentWithChild["related_tasks"]).Contains("子任务验收")) throw new Exception("Subtask relationship missing");
            await Api("PATCH", "/tasks/" + childId, new { done = true });
            if(Convert.ToBoolean((await Api("GET", "/tasks/" + id, null))["done"])) throw new Exception("Child completion incorrectly completed parent");
            await Api("PATCH", "/tasks/" + childId, new { done = false });
            bool styleGrayBeforeTest=grayCompleted,styleStrikeBeforeTest=strikeCompleted;int hideDelayBeforeTest=completedHideDelayMinutes;
            grayCompleted=true;strikeCompleted=true;completedHideDelayMinutes=90;tasks.StrikeCompleted=true;
            var sharedTest = new SharedList(); sharedTest.Items.Add(new PendingItem {Id="test-one",Html="跨日期待办一",NoteHtml="<p>仅编辑窗口显示的备注</p><ul><li>备注列表</li></ul>"}); sharedTest.Items.Add(new PendingItem {Id="test-two",Html="跨日期待办二",Done=true,CompletedAt=DateTimeOffset.UtcNow.ToString("o"),Priority=2});
            await WriteShared(childId,sharedTest);
            await LoadTasks();
            var historicalSharedChild=tasks.Nodes.Find(childId.ToString(),true).Single();
            if(historicalSharedChild.Nodes.Cast<TreeNode>().Any(node=>node.Tag is OutstandingLeaf && ((OutstandingLeaf)node.Tag).Id=="test-two"))throw new Exception("Historical completed outstanding item did not hide immediately");
            RememberOutstandingCompletion(childId,"test-two",true);await LoadTasks();
            if(tasks.Nodes.Find(childId.ToString(),true).Single().Nodes.Cast<TreeNode>().Count(node=>node.Tag is OutstandingLeaf)!=2)throw new Exception("Newly completed outstanding item did not honor the current-session hide delay");
            long oldDay=await SaveProgress(childId,DateTime.Today.AddDays(-2),"第一条", "");
            long sameDay=await SaveProgress(childId,DateTime.Today.AddDays(-2),"第二条", "");
            await SaveProgress(childId,DateTime.Today.AddDays(-2),"合并编辑", "",null,sameDay,"<p>合并编辑</p>",new List<long>{oldDay});
            var sharedHistory=await ReadHistory(childId);
            var parsedShared=ReadShared(sharedHistory);
            if(parsedShared.Items.Count!=2 || parsedShared.Items[0].Done || parsedShared.Items[0].Priority!=defaultPriority || !Plain(parsedShared.Items[0].NoteHtml).Contains("仅编辑窗口显示的备注") || !Plain(parsedShared.Items[0].NoteHtml).Contains("备注列表") || !parsedShared.Items[1].Done || String.IsNullOrWhiteSpace(parsedShared.Items[1].CompletedAt) || parsedShared.Items[1].Priority!=2 || DailyHistory(sharedHistory).Count!=1 || Plain(ProgressBody((string)DailyHistory(sharedHistory)[0]["comment"]))!="合并编辑")throw new Exception("Shared outstanding note, status, priority, completion time or merged history failed");
            var noteLeaf=tasks.Nodes.Find(childId.ToString(),true).Single().Nodes.Cast<TreeNode>().Select(node=>node.Tag as OutstandingLeaf).FirstOrDefault(item=>item!=null && item.Id=="test-one");if(noteLeaf==null || !Plain(noteLeaf.NoteHtml).Contains("仅编辑窗口显示的备注") || tasks.Nodes.Find(childId.ToString(),true).Single().Nodes.Cast<TreeNode>().Any(node=>node.Text.Contains("仅编辑窗口显示的备注")))throw new Exception("Outstanding note leaked into the floating list or was not retained");
            sharedTest.Items.RemoveAt(0);await WriteShared(childId,sharedTest);
            if(ReadShared(await ReadHistory(childId)).Items.Count!=1)throw new Exception("Individual outstanding removal failed");
            await SaveProgress(childId,DateTime.Today.AddDays(-3),"更早一日进展","");
            var editorPictures=new List<PastedImage>();using(var editorBitmap=new Bitmap(48,32))using(var editorCanvas=Graphics.FromImage(editorBitmap))using(var editorStream=new MemoryStream()){editorCanvas.Clear(Color.MediumSeaGreen);editorBitmap.Save(editorStream,System.Drawing.Imaging.ImageFormat.Png);editorPictures.Add(new PastedImage{Bytes=editorStream.ToArray()});}
            await SaveProgress(childId,DateTime.Today,"今日进展缩略图验收","",editorPictures);
            await EditProgress(childId,"子任务验收改名",true,true);
            TestSimpleModeRecovery();
            var beforeSimple=Bounds;SetSimpleMode(true);Size=new Size(230,220);
            if(!simpleMode || content.Visible || toolbar.Visible || taskSurface.Parent!=this || FormBorderStyle!=FormBorderStyle.None)throw new Exception("Simple mode layout failed");
            SetSimpleMode(false);if(Bounds!=beforeSimple || taskSurface.Parent!=content || !toolbar.Visible)throw new Exception("Restore full floating window failed");
            long grandchildId = await CreateSubtask(childId, Convert.ToInt64(parentWithChild["project_id"]), "下级子任务验收");
            await LoadTasks();
            if(tasks.Nodes.Count != 1 || tasks.Nodes[0].Nodes.Cast<TreeNode>().Count(node=>node.Tag is long) != 1 || tasks.Nodes[0].Nodes[0].Nodes.Cast<TreeNode>().Count(node=>node.Tag is long) != 1) throw new Exception("Task hierarchy missing");
            if(tasks.Nodes[0].Nodes[0].Level != 1 || tasks.Nodes[0].Nodes[0].Nodes[0].Level != 2) throw new Exception("Subtask indentation missing");
            using(var bitmap = new Bitmap(Width, Height)) { DrawToBitmap(bitmap, new Rectangle(Point.Empty, Size)); bitmap.Save(Path.Combine(data, "floating-tree-test.png")); }
            var sharedChild=tasks.Nodes.Find(childId.ToString(),true).Single();
            var sharedLeaf=sharedChild.Nodes.Cast<TreeNode>().Single(node=>node.Tag is OutstandingLeaf);
            var leafState=(OutstandingLeaf)sharedLeaf.Tag;
            if(sharedLeaf.Text!="1. [P2] 跨日期待办二" || !leafState.Done || String.IsNullOrWhiteSpace(leafState.CompletedAt) || leafState.Priority!=2 || sharedLeaf.StateImageIndex!=2 || !tasks.DisplayFont(sharedLeaf).Bold || !tasks.DisplayFont(sharedLeaf).Strikeout || sharedLeaf.ForeColor!=Color.FromArgb(100,110,125))throw new Exception("Full mode direct outstanding completion style, time, priority or bold font failed");
            if(singleLine.Parent!=projectRow || !singleLine.Visible || singleLine.AccessibleName!="任务单行显示")throw new Exception("Single-line checkbox is missing from full floating mode");
            rendering=true;singleLine.Checked=true;rendering=false;ApplyTaskTreeLayout();await LoadTasks();
            var flatGrandchild=tasks.Nodes.Find(grandchildId.ToString(),true).Single();taskSurface.Rebuild(true);
            string expectedAncestors=TaskTreeView.SingleLineSeparator+"子任务验收改名"+TaskTreeView.SingleLineSeparator+createdTitle;
            if(tasks.CurrentTaskText(flatGrandchild).EndsWith("下级子任务验收")==false || tasks.AncestorTaskText(flatGrandchild)!=expectedAncestors || flatGrandchild.Level!=0 || tasks.ShowLines || tasks.ShowPlusMinus || taskSurface.NodeBounds(flatGrandchild).IsEmpty || tasks.Nodes.Count!=2)throw new Exception("Single-line task path layout failed: current="+tasks.CurrentTaskText(flatGrandchild)+" ancestors="+tasks.AncestorTaskText(flatGrandchild)+" expected="+expectedAncestors+" level="+flatGrandchild.Level+" rootCount="+tasks.Nodes.Count+" lines="+tasks.ShowLines+" roots="+tasks.ShowRootLines+" plus="+tasks.ShowPlusMinus+" visible="+!taskSurface.NodeBounds(flatGrandchild).IsEmpty);
            if(tasks.Nodes.Find(id.ToString(),true).Length!=0 || tasks.Nodes.Find(childId.ToString(),true).Length!=0)throw new Exception("Single-line mode retained a task that has child tasks");
            sharedLeaf=tasks.Nodes.Cast<TreeNode>().Single(node=>node.Tag is OutstandingLeaf);leafState=(OutstandingLeaf)sharedLeaf.Tag;
            string expectedOutstandingPath=TaskTreeView.SingleLineSeparator+"子任务验收改名"+TaskTreeView.SingleLineSeparator+createdTitle;
            if(sharedLeaf.Parent!=null || tasks.AncestorTaskText(sharedLeaf)!=expectedOutstandingPath)throw new Exception("Single-line outstanding path layout failed");
            for(int flatIndex=0;flatIndex<tasks.Nodes.Count;flatIndex++)if(!Regex.IsMatch(tasks.CurrentTaskText(tasks.Nodes[flatIndex]),"^"+(flatIndex+1)+@"\.\s"))throw new Exception("Single-line items retained hierarchical sequence numbers: "+tasks.Nodes[flatIndex].Text);
            taskSurface.Rebuild(true);var grandchildCheck=taskSurface.CheckBounds(flatGrandchild);
            if(grandchildCheck.IsEmpty || flatGrandchild.StateImageIndex!=0)throw new Exception("Single-line task completion box is not visible");
            SaveBounds();var singleLineSettings=ReadObject(File.ReadAllText(Path.Combine(data,"floating-window.json")));if(!Convert.ToBoolean(singleLineSettings["singleLine"]))throw new Exception("Single-line preference was not persisted");
            using(var bitmap = new Bitmap(Width, Height)) { DrawToBitmap(bitmap, new Rectangle(Point.Empty, Size)); bitmap.Save(Path.Combine(data, "floating-single-line-full-test.png")); }
            taskSurface.TestClick(grandchildCheck,1);
            bool flatCompleted=false;for(int attempt=0;attempt<40;attempt++){await Task.Delay(50);if(Convert.ToBoolean((await Api("GET","/tasks/"+grandchildId,null))["done"])){flatCompleted=true;break;}}
            if(!flatCompleted)throw new Exception("Single-line custom completion box did not persist");while(busy)await Task.Delay(20);await Complete(grandchildId,false);
            sharedLeaf=tasks.Nodes.Cast<TreeNode>().Single(node=>node.Tag is OutstandingLeaf);leafState=(OutstandingLeaf)sharedLeaf.Tag;
            sharedLeaf.EnsureVisible();tasks.Refresh();taskSurface.Rebuild(true);var outstandingCheck=taskSurface.CheckBounds(sharedLeaf);if(outstandingCheck.IsEmpty)throw new Exception("Outstanding completion box is not visible");
            taskSurface.TestClick(outstandingCheck,1);
            bool outstandingReopened=false;for(int attempt=0;attempt<40;attempt++){await Task.Delay(50);var state=ReadShared(await ReadHistory(childId));if(state.Items.Count==1 && !state.Items[0].Done){outstandingReopened=true;break;}}
            if(!outstandingReopened)throw new Exception("Outstanding completion box click did not persist");while(busy)await Task.Delay(20);
            var reopenedOutstanding=ReadShared(await ReadHistory(childId)).Items.Single();if(!String.IsNullOrWhiteSpace(reopenedOutstanding.CompletedAt))throw new Exception("Reopened outstanding item retained its completion time");
            sharedLeaf=tasks.Nodes.Cast<TreeNode>().Single(node=>node.Tag is OutstandingLeaf);
            var reopenedCheck=taskSurface.CheckBounds(sharedLeaf);
            if(reopenedCheck.IsEmpty)throw new Exception("Reopened outstanding checkbox is not visible");
            taskSurface.TestClick(reopenedCheck,1);
            for(int attempt=0;attempt<80 && (completionPending || busy);attempt++)await Task.Delay(25);
            var completedAgain=ReadShared(await ReadHistory(childId)).Items.Single();
            if(!completedAgain.Done || String.IsNullOrWhiteSpace(completedAgain.CompletedAt) || completionPending || busy)
                throw new Exception("Checking an outstanding item did not save and refresh its completion");
            sharedLeaf=tasks.Nodes.Cast<TreeNode>().Single(node=>node.Tag is OutstandingLeaf);
            await CompleteOutstanding((OutstandingLeaf)sharedLeaf.Tag,false);
            grayCompleted=styleGrayBeforeTest;strikeCompleted=styleStrikeBeforeTest;completedHideDelayMinutes=hideDelayBeforeTest;tasks.StrikeCompleted=strikeCompleted;
            await UpdateOutstandingState(childId,"test-two",null,4);var updatedShared=ReadShared(await ReadHistory(childId));
            if(updatedShared.Items.Count!=1 || updatedShared.Items[0].Done || updatedShared.Items[0].Priority!=4)throw new Exception("Outstanding completion or priority update failed");
            await LoadTasks();taskSurface.Rebuild(true);sharedLeaf=tasks.Nodes.Cast<TreeNode>().Single(node=>node.Tag is OutstandingLeaf);leafState=(OutstandingLeaf)sharedLeaf.Tag;
            if(tasks.CurrentTaskText(sharedLeaf)!="1. [P4] 跨日期待办二" || leafState.Done || sharedLeaf.StateImageIndex!=0 || taskSurface.CheckBounds(sharedLeaf).IsEmpty)throw new Exception("Outstanding completion or priority refresh failed");
            tasks.SelectedNode=sharedLeaf;int beforeModeLoad=taskLoadVersion;
            SetSimpleMode(true);Size=new Size(330,260);
            if(sharedLeaf.Parent!=null || tasks.SelectedNode!=sharedLeaf || taskLoadVersion!=beforeModeLoad)throw new Exception("Mode switch changed shared task data or selection");
            flatGrandchild=tasks.Nodes.Find(grandchildId.ToString(),true).Single();
            if(!singleLine.Checked || !tasks.SingleLinePaths || tasks.AncestorTaskText(flatGrandchild)!=expectedAncestors || taskSurface.NodeBounds(flatGrandchild).IsEmpty || !tasks.DisplayFont(sharedLeaf).Bold)throw new Exception("Simple mode did not retain single-line paths or bold outstanding items");
            using(var bitmap = new Bitmap(Width, Height)) { DrawToBitmap(bitmap, new Rectangle(Point.Empty, Size)); bitmap.Save(Path.Combine(data, "floating-single-line-simple-test.png")); }
            using(var bitmap = new Bitmap(Width, Height)) { DrawToBitmap(bitmap, new Rectangle(Point.Empty, Size)); bitmap.Save(Path.Combine(data, "floating-simple-test.png")); }
            ShowSimpleModeRestore();
            using(var bitmap = new Bitmap(Width, Height)) { DrawToBitmap(bitmap, new Rectangle(Point.Empty, Size)); bitmap.Save(Path.Combine(data, "floating-simple-selected-test.png")); }
            restoreSimple.PerformClick();if(simpleMode)throw new Exception("Simple mode restore button failed");
            if(sharedLeaf.Parent!=null || tasks.SelectedNode!=sharedLeaf || taskLoadVersion!=beforeModeLoad)throw new Exception("Full mode restore changed shared task data or selection");
            rendering=true;singleLine.Checked=false;rendering=false;ApplyTaskTreeLayout();SaveBounds();await LoadTasks();
            tasks.Nodes[0].Collapse(); collapsedTasks.Clear(); LoadTreePreferences(); await LoadTasks();
            if(tasks.Nodes[0].IsExpanded || !collapsedTasks.Contains(id)) throw new Exception("Collapsed state not retained");
            search.Text = "下级子任务验收"; await LoadTasks();
            if(tasks.Nodes.Count != 1 || !tasks.Nodes[0].IsExpanded || tasks.Nodes[0].Nodes[0].Nodes.Cast<TreeNode>().Count(node=>node.Tag is long) != 1) throw new Exception("Search lost hierarchy");
            search.Clear(); await LoadTasks(); tasks.Nodes[0].Expand();
            if(collapsedTasks.Contains(id)) throw new Exception("Expand state not retained");
            await Api("PATCH", "/tasks/" + id, new { done = true }); await LoadTasks();
            if(tasks.Nodes.Count != 1 || !tasks.Nodes[0].Checked || tasks.Nodes[0].Nodes.Cast<TreeNode>().Count(node=>node.Tag is long) != 1) throw new Exception("Completed ancestor lost pending children");
            await Api("PATCH", "/tasks/" + id, new { done = false });
            long levelFour = await CreateSubtask(grandchildId, Convert.ToInt64(parentWithChild["project_id"]), "第四级验收");
            long levelFive = await CreateSubtask(levelFour, Convert.ToInt64(parentWithChild["project_id"]), "第五级验收");
            if(await TaskHierarchySpan(levelFive) != 5) throw new Exception("Five-level depth calculation failed");
            int tasksBeforeRejection = Convert.ToInt32((await Api("GET", "/tasks", null))["total"]);
            bool sixthBlocked = false;
            try { await CreateSubtask(levelFive, Convert.ToInt64(parentWithChild["project_id"]), "不应创建的第六级"); }
            catch(Exception e) { if(e.Message == TaskDepthMessage) sixthBlocked = true; else throw; }
            if(!sixthBlocked) throw new Exception("Sixth level was not blocked before creation");
            var rejectedTasks = await Api("GET", "/tasks", null);
            if(Convert.ToInt32(rejectedTasks["total"]) != tasksBeforeRejection) throw new Exception("Depth rejection left an orphan task");
            await Api("DELETE", "/tasks/" + levelFive, null);
            await Api("DELETE", "/tasks/" + levelFour, null);
            await Api("DELETE", "/tasks/" + grandchildId, null);
            await Api("DELETE", "/tasks/" + childId, null);
            int completionDelayBeforeFinal=completedHideDelayMinutes;completedHideDelayMinutes=90;recentlyCompletedTasks.Remove(id);
            await Api("PATCH","/tasks/"+id,new{done=true});await LoadTasks();
            if(tasks.Nodes.Count!=0)throw new Exception("Historical completed task did not hide immediately");
            await Api("PATCH","/tasks/"+id,new{done=false});await LoadTasks();
            await Complete(id);
            var saved = await Api("GET", "/tasks/" + id, null);
            if(!Convert.ToBoolean(saved["done"])) throw new Exception("Completion was not persisted");
            if((string)saved["description"] != "保留已有进展") throw new Exception("Completion changed the description");
            if(tasks.Nodes.Count != 1 || !tasks.Nodes[0].Checked) throw new Exception("Newly completed task did not honor the current-session hide delay");
            recentlyCompletedTasks[id]=DateTime.UtcNow.AddMinutes(-91);await LoadTasks();
            if(tasks.Nodes.Count != 0) throw new Exception("Completed task remained visible after the current-session hide delay expired");
            rendering = true; showCompleted.Checked = true; rendering = false; await Reload();
            if(tasks.Nodes.Count != 1 || !tasks.Nodes[0].Checked) throw new Exception("Completed task not visible or not checked");
            search.Text = createdTitle; await Reload();
            if(tasks.Nodes.Count != 1) throw new Exception("Completed search failed");
            await Complete(id, false);
            saved = await Api("GET", "/tasks/" + id, null);
            if(Convert.ToBoolean(saved["done"]) || tasks.Nodes[0].Checked) throw new Exception("Reopen failed");
            completedHideDelayMinutes=0;
            await Complete(id);
            SaveBounds();
            var settings = ReadObject(File.ReadAllText(Path.Combine(data, "floating-window.json")));
            if(!Convert.ToBoolean(settings["showCompleted"])) throw new Exception("Filter preference not saved");
            rendering = true; showCompleted.Checked = false; rendering = false; search.Clear(); await Reload();
            if(tasks.Nodes.Count != 0) throw new Exception("Hide completed failed");
            completedHideDelayMinutes=completionDelayBeforeFinal;
            var project = projects.SelectedItem as Project;
            var ids = new List<long>();
            {
                for(int i = 0; i < 51; i++) { var task = await Api("POST", "/projects/" + project.Id + "/tasks", new { title = "分页验收事项 " + i }); ids.Add(Convert.ToInt64(task["id"])); }
                page = 1; await Reload(); if(tasks.Nodes.Count != 51) throw new Exception("Task list still paginates instead of scrolling all task groups");
                search.Text = "分页验收事项 50"; page = 1; await Reload(); if(tasks.Nodes.Count != 1) throw new Exception("Search failed");
            }
            { foreach(long testId in ids) await Api("DELETE", "/tasks/" + testId, null); search.Clear(); page = 1; }
            await TestBrowserSession();
            await TestInteractions();
            await TestPriorityFilter();
            TestTaskSurfaceLayout();
            await TestSimpleOutstandingDetails();
            TestSimpleOutstandingActions();
            await TestUndo();
            await TestProgressReferences();
            await TestAutoRefresh();
            token = "expired"; await Reload();
            if(status.ForeColor != ForeColor) throw new Exception("Session refresh failed");
            pin.Checked = false; if(TopMost) throw new Exception("Unpin failed"); pin.Checked = true;
            Close();
            if(closing || IsDisposed || ShowInTaskbar || Visible || !tray.Visible) throw new Exception("Close must hide to tray without a taskbar entry");
            await Api("GET", "/projects", null);
            RestoreWindow();
            if(!Visible || WindowState != FormWindowState.Normal || ShowInTaskbar) throw new Exception("Tray restore failed");
            WindowState = FormWindowState.Minimized;
            if(Visible || ShowInTaskbar || !tray.Visible) throw new Exception("Minimize must hide to tray");
            RestoreWindow(); SetSimpleMode(true); Close();
            if(Visible || ShowInTaskbar || !tray.Visible || closing) throw new Exception("Simple window must hide to tray");
            RestoreWindow();
            if(!simpleMode || !Visible || ShowInTaskbar) throw new Exception("Simple window tray restore failed");
            SetSimpleMode(false);
            rendering = true; showCompleted.Checked = true; rendering = false; await Reload();
            using(var bitmap = new Bitmap(Width, Height)) { DrawToBitmap(bitmap, new Rectangle(Point.Empty, Size)); bitmap.Save(Path.Combine(data, "floating-test.png")); }
            File.WriteAllText(Path.Combine(data, "floating-test.txt"), "PASS: tray reset-to-center and persistent edge hide/hover restore, bottom new-item button and labeled editor, responsive text fields after repeated width changes, all task groups scroll without pagination, double-click leaves expansion unchanged, shortcut-only undo and F5 refresh, persistent grouped undo, stale undo rejection, unrelated updates preserved, undo task/comment/delete/move/image, native text shortcut isolation, drag/drop reparent and order, outstanding move with image migration, priority sorting, image gallery, numbering, five-level task limit, rejected sixth level without orphan, tray-only startup, close/minimize to tray, full/simple tray restore, simple mode, resizing, restore button, shared direct outstanding tree across modes, configurable completed gray/strikeout and delayed hide, bold outstanding items, persisted full/simple single-line task paths, layout-only mode switches, shared list, same-day merge, full error diagnostics, Windows error code, session redaction, hierarchy, nested indentation, collapse/expand retention, search ancestors, completed parent context, show/hide completed, reopen, completed search, saved filter preference, create, complete preserving description, search, independent browser session, pin, restore; TopMost=" + TopMost);
        } catch(Exception e) { File.WriteAllText(Path.Combine(data, "floating-test.txt"), "FAIL: " + e); Environment.ExitCode = 1; }
        finally { allowExit = true; Close(); }
    }
    protected override void Dispose(bool disposing) { if(disposing) { DisposeNewTaskEntryDismissal(); DisposeEdgeHide(); DisposeAutoRefresh(); timer.Dispose(); hoverTimer.Dispose(); progressTip.Dispose(); tray.Dispose(); DisposeUpdateNotifications(); http.Dispose(); markdownExportHttp.Dispose(); } base.Dispose(disposing); }
}

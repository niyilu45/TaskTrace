$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path $PSScriptRoot -Parent
$testRoot = Join-Path $repoRoot ('.local-build/floating-visibility-tests/' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $testRoot -Force | Out-Null
$source = '
using System;
using System.IO;
using System.Collections;
using System.Collections.Generic;
using System.Linq;
using System.Drawing;
using System.Net;
using System.Net.Http;
using System.Threading;
using System.Threading.Tasks;
using System.Web;
using System.Web.Script.Serialization;
using System.Windows.Forms;
internal sealed class VisibilityApi : HttpMessageHandler {
    internal readonly List<Dictionary<string,object>> Tasks=new List<Dictionary<string,object>>();
    internal readonly Dictionary<long,List<Dictionary<string,object>>> Notes=new Dictionary<long,List<Dictionary<string,object>>>();
    internal int TaskPages,CommentReads,ProjectReads;
    internal TaskCompletionSource<bool> HoldProjectReads;
    internal VisibilityApi(){
        for(int id=1;id<=210;id++)Tasks.Add(new Dictionary<string,object>{{"id",id},{"title","task "+id},{"done",id==10},{"priority",3},{"comment_count",0}});
        Tasks[1]["related_tasks"]=new Dictionary<string,object>{{"parenttask",new[]{new Dictionary<string,object>{{"id",1}}}}};
        Tasks[2]["related_tasks"]=new Dictionary<string,object>{{"parenttask",new[]{new Dictionary<string,object>{{"id",2}}}}};
        AddNote(1,"root-leaf","Root pending",1,false);AddNote(2,"child-leaf","Needle pending",2,false);AddNote(10,"done-owner-leaf","Still unfinished",2,false);
    }
    internal void AddNote(long task,string id,string title,int priority,bool done) {
        Notes[task]=new List<Dictionary<string,object>>{new Dictionary<string,object>{{"id",task*100},{"comment","<h3 data-tasktrace-comment-type=\"outstanding\">TaskTrace 遗留事项清单</h3><ul><li data-id=\""+id+"\" data-priority=\""+priority+"\" data-done=\""+done.ToString().ToLowerInvariant()+"\">"+title+"</li></ul>"}}};
        Tasks.Single(t=>Convert.ToInt64(t["id"])==task)["comment_count"]=1;
    }
    protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,CancellationToken cancellation) {
        if(request.Method!=HttpMethod.Get)throw new Exception("Visibility test tried to write data: "+request.RequestUri);
        string path=request.RequestUri.AbsolutePath;var q=HttpUtility.ParseQueryString(request.RequestUri.Query);int p=q["page"]==null?1:Int32.Parse(q["page"]);
        object result;
        if(path.EndsWith("/tasktrace/undo"))result=new{id=0,label=""};
        else if(path.EndsWith("/projects")){
            ProjectReads++;result=new{items=new[]{new{id=1,title="Fixture project"}},total=1};
            if(HoldProjectReads!=null)return HoldProjectReads.Task.ContinueWith(_=>
                new HttpResponseMessage(HttpStatusCode.OK){Content=new StringContent(new JavaScriptSerializer().Serialize(result))});
        }
        else if(path.EndsWith("/views"))result=new{items=new object[0]};
        else if(path.EndsWith("/tasks")){TaskPages++;result=new{items=Tasks.OrderByDescending(t=>Convert.ToInt64(t["id"])).Skip((p-1)*100).Take(100).ToArray(),total_pages=3,total=Tasks.Count};}
        else if(path.EndsWith("/comments")){
            CommentReads++;long id=Int64.Parse(path.Split(''/'')[4]);List<Dictionary<string,object>> history;
            if(!Notes.TryGetValue(id,out history))history=new List<Dictionary<string,object>>();
            result=new{items=history.ToArray(),total_pages=1,total=history.Count};
        } else throw new Exception("Unexpected fixture read: "+path);
        return Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK){Content=new StringContent(new JavaScriptSerializer().Serialize(result))});
    }
}
internal sealed partial class FloatingWindow {
    MouseButtons fixtureMouseButtons;
    Point fixtureMousePosition;
    internal FloatingWindow(string directory,VisibilityApi api,bool test=true) {
        root=directory;data=directory;url="http://127.0.0.1:1";selfTest=test;
        http.Dispose();http=new HttpClient(api);token="fixture";
        projects.Items.Add(new Project{Id=1,Title="Fixture project"});projects.SelectedIndex=0;projectsDirty=false;
        ShowInTaskbar=false;Opacity=0;ClientSize=new Size(450,300);
        Controls.Add(taskSurface);taskSurface.ModelUpdating=()=>rendering;taskSurface.Bind(tasks);showCompleted.Checked=true;InitializeDisplayStatusFilter();
        toolbar=new FlowLayoutPanel();Disposed+=delegate {toolbar.Dispose();};
        searchRow=CreateFilterRow();
        for(int row=0;row<6;row++)content.RowStyles.Add(new RowStyle(SizeType.Absolute,0));
        InitializeStatusRow();
    }
    bool HasVisibleLeaf(string id) {return OutstandingDescendants(tasks.Nodes).Any(node=>node.Tag is OutstandingLeaf && ((OutstandingLeaf)node.Tag).Id==id);}
    static bool AncestorsExpanded(TreeNode node) {
        for(var parent=node.Parent;parent!=null;parent=parent.Parent)if(!parent.IsExpanded)return false;
        return true;
    }
    async Task ReadVisibility(bool background=false,bool filterOnly=false) {
        if(!await LoadTasks(background,filterOnly))throw new Exception("Current load was cancelled: visible="+Visible+
            ", busy="+busy+", rendering="+rendering+", dragging="+dragging+", interacting="+AutoRefreshInteractionActive());
        // Production keeps the native TreeView off-screen. Do not explicitly rebuild here:
        // a completed data load must publish usable rows to the actual content surface.
        await Task.Delay(20);
        var nodes=OutstandingDescendants(tasks.Nodes).ToList();
        foreach(var node in nodes.Where(node=>AncestorsExpanded(node)))
            if(taskSurface.NodeBounds(node).IsEmpty)throw new Exception("MODEL_LOADED_VIEW_BLANK: loaded task has no measured surface row: "+node.Text);
        if(nodes.GroupBy(RefreshNodeKey).Any(group=>group.Count()>1))throw new Exception("Refresh duplicated task/outstanding entries.");
    }
    void ExpectTaskIds(params long[] expected) {
        var actual=SimpleTaskNodes(tasks.Nodes).Select(node=>(long)node.Tag).OrderBy(id=>id);
        if(!actual.SequenceEqual(expected.OrderBy(id=>id)))throw new Exception("Task ancestor/sibling filtering failed: "+String.Join(",",actual));
    }
    internal async Task TestSearchCounters(VisibilityApi api) {
        SetDisplayStatuses(displayStates);visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));
        foreach(bool flat in new[]{false,true}) {
            rendering=true;singleLine.Checked=flat;rendering=false;ApplyTaskTreeLayout();search.Text="";
            await ReadVisibility();int count=searchTotalCount;
            if(count<=210 || searchMatchedCount!=count || searchCountLabel.Text!=count+"项")
                throw new Exception("Search total omitted tasks or outstanding items");
            int reads=api.TaskPages+api.CommentReads;
            search.Text="Needle";await ReadVisibility(false,true);
            if(searchMatchedCount!=1 || searchTotalCount!=count || searchCountLabel.Text!="1项")
                throw new Exception("Search counter counts contextual ancestors or changes the unfiltered total");
            search.Text="not-a-real-task-or-item";await ReadVisibility(false,true);
            if(searchMatchedCount!=0 || searchTotalCount!=count)throw new Exception("Zero matches lost the project total");
            search.Text="";await ReadVisibility(false,true);
            if(api.TaskPages+api.CommentReads!=reads)throw new Exception("Typing a filter reloaded server data instead of using the current snapshot");
            if(searchMatchedCount!=count || content.RowStyles[5].Height!=0 || status.Visible)
                throw new Exception("Normal search result retained a bottom status row");
        }
        status.Text="操作失败，点击查看错误";
        if(!status.Visible || content.RowStyles[5].Height<=0)throw new Exception("Removing the count row hid actionable errors");
        SetTaskSummary("正在同步…");
        if(status.Visible || content.RowStyles[5].Height!=0)throw new Exception("Loading recreated the count row");
        pin.Checked=false;SaveBounds();pin.Checked=true;LoadBounds();
        if(pin.Checked || TopMost)throw new Exception("Topmost setting did not survive reload");
        pin.Checked=true;rendering=true;singleLine.Checked=false;rendering=false;ApplyTaskTreeLayout();
        Console.WriteLine("PASS search counters: tasks and outstanding entries, stable pre-search total, matching ancestors excluded, tree/flat modes, zero/cleared search, hidden count row and retained errors; local topmost preference reload.");
    }
    internal async Task TestNewChildrenAndLegacyLists(VisibilityApi api) {
        visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));showCompleted.Checked=true;search.Text="";
        singleLine.Checked=false;tasks.SingleLinePaths=false;
        await ReadVisibility();
        var failures=new List<string>();
        api.Tasks.Add(new Dictionary<string,object>{{"id",211},{"title","Newly shared child"},{"done",false},{"priority",3},{"comment_count",0},
            {"related_tasks",new Dictionary<string,object>{{"parenttask",new[]{new Dictionary<string,object>{{"id",4}}}}}}});
        api.AddNote(5,"new-leaf","Newly shared outstanding",7,false);
        await ReadVisibility(true);
        var child=tasks.Nodes.Find("211",true).Single();
        var outstanding=OutstandingDescendants(tasks.Nodes).Single(n=>n.Tag is OutstandingLeaf && ((OutstandingLeaf)n.Tag).Id=="new-leaf");
        if(taskSurface.NodeBounds(child).IsEmpty)failures.Add("First child under a previously childless task is incorrectly collapsed during background refresh.");
        if(taskSurface.NodeBounds(outstanding).IsEmpty)failures.Add("First outstanding item under a previously childless task is incorrectly collapsed during background refresh.");
        api.AddNote(6,"quoted","Single quoted item",2,false);
        api.Notes[6][0]["comment"]="<h3>TaskTrace 遗留事项清单</h3><ul><li data-id=''quoted'' data-priority=''2''>Single quoted item</li><li data-id=bare data-priority=3>Bare attribute item</li><li>Legacy ID-less item</li></ul>";
        api.AddNote(7,"mentioned-heading","Saved outstanding",7,false);
        api.Notes[7].Add(new Dictionary<string,object>{{"id",9999},{"comment","<p>检查 TaskTrace 遗留事项清单 后继续</p>"}});
        await ReadVisibility();
        foreach(string id in new[]{"quoted","bare","item-2","mentioned-heading"})if(!HasVisibleLeaf(id))failures.Add("Saved outstanding item is not parsed: "+id);
        if(failures.Count>0)throw new Exception(String.Join(Environment.NewLine,failures));
        var parent=tasks.Nodes.Find("4",true).Single();parent.Collapse();collapsedTasks.Add(4);
        api.AddNote(4,"collapsed-leaf","Keep manually collapsed",7,false);await ReadVisibility(true);
        if(tasks.Nodes.Find("4",true).Single().IsExpanded)throw new Exception("A user-collapsed branch was expanded by new outstanding content.");
        foreach(bool simple in new[]{false,true}) {
            simpleMode=simple;await ReadVisibility();
            foreach(string id in new[]{"quoted","bare","item-2","mentioned-heading","new-leaf"})
                if(!HasVisibleLeaf(id))throw new Exception("A parsed item is missing in full/simple tree mode: "+id);
            singleLine.Checked=true;tasks.SingleLinePaths=true;await ReadVisibility();
            foreach(string id in new[]{"quoted","bare","item-2","mentioned-heading","new-leaf"})
                if(!HasVisibleLeaf(id))throw new Exception("A parsed item is missing in flat mode: "+id);
            singleLine.Checked=false;tasks.SingleLinePaths=false;
        }
        var nested=ReadShared(new List<Dictionary<string,object>>{new Dictionary<string,object>{{"id",1},{"comment",
            "<h3>TaskTrace <span>遗留事项清单</span></h3><ul><li data-id=''a&amp;b'' title=''a > b'' data-done=true data-priority=2 data-progress=30 data-reminder=''2026-12-01T09:00:00Z''>Main<ul><li data-id=nested>Nested bullet</li></ul><img src=''/image/1''><aside data-tasktrace-outstanding-note=true hidden>Memo<ol><li>Memo bullet</li></ol><img src=''/image/2''></aside></li><li data-id=second>Next<li data-id=third>Last</ul>"}}});
        var first=nested.Items.First();
        if(nested.Items.Count!=3 || first.Id!="a&b" || !first.Done || first.Priority!=2 || first.Completion!=30 || first.ReminderAt!="2026-12-01T09:00:00Z" ||
            !first.Html.Contains("Nested bullet") || !first.Html.Contains("/image/1") || first.Html.Contains("Memo") || !first.NoteHtml.Contains("/image/2") ||
            nested.Items[1].Html!="Next" || nested.Items[2].Html!="Last")
            throw new Exception("Nested bullets/images/notes/metadata or optional list closing tags were lost.");
        if(IsSharedComment("<p title=''mention data-tasktrace-comment-type=outstanding''>Normal</p>"))
            throw new Exception("An attribute-looking phrase in a normal comment became a shared list.");
        Console.WriteLine("PASS: new synchronized children are visible, manual collapse survives; legacy lists, nested bullets, images, memo, metadata and ordinary heading mentions work in full/simple/tree/flat modes.");
    }
    internal async Task TestStatusFilters(VisibilityApi api) {
        visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));search.Text="";completedHideDelayMinutes=0;
        api.Tasks[0]["status"]="hold";api.Tasks[1]["status"]="doing";api.Tasks[2]["status"]="to-do";
        api.Tasks[3]["status"]="done";api.Tasks[3]["done"]=true;api.Tasks[4]["status"]="hold";api.Tasks[5]["status"]="doing";
        for(int mask=0;mask<16;mask++) {
            var selected=displayStates.Where((state,index)=>(mask&(1<<index))!=0).ToArray();SetDisplayStatuses(selected);
            foreach(bool simple in new[]{false,true}) {
                simpleMode=simple;await ReadVisibility();
                Func<long,bool> exists=id=>tasks.Nodes.Find(id.ToString(),true).Any();
                if(exists(4)!=selected.Contains("done")||exists(5)!=selected.Contains("hold")||exists(6)!=selected.Contains("doing"))
                    throw new Exception("Independent task status filters failed for mask "+mask);
                if(HasVisibleLeaf("child-leaf")!=selected.Contains("to-do"))throw new Exception("Outstanding status filter disagrees with task filter.");
                if(selected.Contains("to-do")&&(!exists(1)||!exists(2)||!exists(3)))throw new Exception("Matched child lost its ancestors.");
                if(mask==0&&tasks.Nodes.Count!=0)throw new Exception("Explicit empty status filter still shows items.");
            }
        }
        simpleMode=false;SetDisplayStatuses(new[]{"doing"});await ReadVisibility();
        completedHideDelayMinutes=5;RememberTaskCompletion(6,true);api.Tasks[5]["done"]=true;api.Tasks[5]["status"]="done";
        await ReadVisibility();if(!tasks.Nodes.Find("6",true).Any())throw new Exception("Newly completed doing task lost its hide delay.");
        SetDisplayStatuses(new string[0]);await ReadVisibility();if(tasks.Nodes.Count!=0)throw new Exception("Completion grace overrides explicit empty selection.");
        SetDisplayStatuses(new[]{"hold","doing"});SaveBounds();SetDisplayStatuses(displayStates);LoadBounds();
        if(!SelectedDisplayStatuses().SequenceEqual(new[]{"doing","hold"}))throw new Exception("Status preferences did not survive reload.");
        SetDisplayStatuses(new string[0]);SaveBounds();SetDisplayStatuses(displayStates);LoadBounds();
        if(SelectedDisplayStatuses().Length!=0)throw new Exception("Empty saved selection was reset to defaults.");
        RefreshDisplayStatusMenu();
        var all=displayStatusMenu.Items.OfType<ToolStripMenuItem>().First();if(all.CheckState!=CheckState.Unchecked)throw new Exception("All checkbox is not empty.");
        SetDisplayStatuses(new[]{"to-do"});if(all.CheckState!=CheckState.Indeterminate)throw new Exception("All checkbox does not reflect a partial selection.");
        SetDisplayStatuses(displayStates);if(all.CheckState!=CheckState.Checked)throw new Exception("All checkbox did not reflect all four states.");
        api.Tasks[3]["done"]=false;api.Tasks[5]["done"]=false;
        foreach(var task in api.Tasks)task.Remove("status");completedHideDelayMinutes=0;recentlyCompletedTasks.Clear();recentlyCompletedTaskStates.Clear();
        Console.WriteLine("PASS all 16 status selections, full/simple parity, ancestor retention, outstanding states, done grace, local preference reload and all/partial/none checkbox states.");
    }
    internal async Task TestRowTypeFilters() {
        visiblePriorities.Clear();
        visiblePriorities.UnionWith(Enumerable.Range(0,10));
        SetDisplayStatuses(displayStates);
        search.Text="";
        var taskItem=displayStatusMenu.Items.OfType<ToolStripMenuItem>().Single(item=>Convert.ToString(item.Tag)=="tasks");
        var outstandingItem=displayStatusMenu.Items.OfType<ToolStripMenuItem>().Single(item=>Convert.ToString(item.Tag)=="outstanding");
        Func<long,bool> hasTask=id=>tasks.Nodes.Find(id.ToString(),true).Length!=0;
        foreach(bool simple in new[]{false,true}) {
            simpleMode=simple;
            singleLine.Checked=true;
            tasks.SingleLinePaths=true;
            RefreshDisplayStatusMenu();
            await ReadVisibility();
            if(!taskItem.Checked || !taskItem.Enabled || !outstandingItem.Checked || !outstandingItem.Enabled)
                throw new Exception("Both row types should start selected and editable in flat mode.");
            if(hasTask(1) || hasTask(2) || !hasTask(3) || !hasTask(10) || !HasVisibleLeaf("done-owner-leaf") ||
                tasks.Nodes.Cast<TreeNode>().Any(row=>row.Parent!=null || row.Nodes.Count>0))
                throw new Exception("Flat mode must show only deepest tasks and separate outstanding rows, even under the same task.");

            search.Text="task 1";
            await ReadVisibility();
            if(hasTask(1) || hasTask(2) || hasTask(3))
                throw new Exception("A search promoted a parent to a flat task row when its children were filtered.");
            search.Text="";
            await ChangeDisplayRowType(true);
            if(taskItem.Checked || !taskItem.Enabled || SimpleTaskNodes(tasks.Nodes).Any() || !HasVisibleLeaf("root-leaf"))
                throw new Exception("Turning off task rows in flat mode also removed independently visible outstanding rows.");
            await ChangeDisplayRowType(false);
            if(outstandingItem.Checked || !outstandingItem.Enabled || tasks.Nodes.Count!=0)
                throw new Exception("Turning off both row types in flat mode should show no rows.");
            displayTasks=true;
            displayOutstanding=true;
            LoadBounds();
            RefreshDisplayStatusMenu();
            if(taskItem.Checked || outstandingItem.Checked)
                throw new Exception("Row-type choices did not survive reloading preferences.");

            singleLine.Checked=false;
            tasks.SingleLinePaths=false;
            RefreshDisplayStatusMenu();
            await ReadVisibility();
            if(!taskItem.Checked || taskItem.Enabled || !outstandingItem.Enabled || outstandingItem.Checked ||
                !hasTask(1) || tasks.Nodes.Find("3",true).Single().Parent!=tasks.Nodes.Find("2",true).Single() ||
                OutstandingDescendants(tasks.Nodes).Any(row=>row.Tag is OutstandingLeaf))
                throw new Exception("Tree mode did not retain the task hierarchy, lock task selection, and hide outstanding rows.");
            await ChangeDisplayRowType(true);
            await ChangeDisplayRowType(false);
            if(!taskItem.Checked || taskItem.Enabled || !outstandingItem.Checked || !HasVisibleLeaf("root-leaf"))
                throw new Exception("Tree mode must allow switching outstanding rows on while keeping task selection locked.");

            singleLine.Checked=true;
            tasks.SingleLinePaths=true;
            RefreshDisplayStatusMenu();
            await ReadVisibility();
            if(taskItem.Checked || !taskItem.Enabled || SimpleTaskNodes(tasks.Nodes).Any() || !HasVisibleLeaf("root-leaf"))
                throw new Exception("Tree mode overwrote the saved flat task choice.");
            await ChangeDisplayRowType(true);
            await ChangeDisplayRowType(false);
            if(!taskItem.Checked || outstandingItem.Checked || !hasTask(10) ||
                tasks.Nodes.Cast<TreeNode>().Any(row=>!(row.Tag is long)))
                throw new Exception("Task-only flat mode lost a deepest task or showed outstanding rows.");
            await ChangeDisplayRowType(false);
        }
        simpleMode=false;
        singleLine.Checked=false;
        tasks.SingleLinePaths=false;
        RefreshDisplayStatusMenu();
        Console.WriteLine("PASS: independent row-type filters, separate deepest task and outstanding rows, tree task lock, and preference reload in full/simple modes.");
    }
    internal async Task TestLayoutSelection(VisibilityApi api) {
        simpleMode=false;search.Text="";displayTasks=displayOutstanding=true;SetDisplayStatuses(displayStates);
        visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));collapsedTasks.Clear();
        singleLine.Checked=false;ApplyTaskTreeLayout();
        api.Tasks[178]["related_tasks"]=new Dictionary<string,object>{{"parenttask",new[]{new Dictionary<string,object>{{"id",178}}}}};
        api.Tasks[179]["related_tasks"]=new Dictionary<string,object>{{"parenttask",new[]{new Dictionary<string,object>{{"id",179}}}}};
        api.AddNote(179,"same-id","Identical item title",2,false);
        api.AddNote(180,"same-id","Identical item title",8,false);
        await ReadVisibility();
        EventHandler changed=async delegate {await ChangeTaskTreeLayout();};
        singleLine.CheckedChanged+=changed;
        try {
            SelectLayoutRow("task:180");
            taskSurface.TestScrollTo(0,0);
            await ToggleLayout(true,"task:180");
            if(tasks.SelectedNode.Parent!=null || taskSurface.ScrollOffset.Y==0)
                throw new Exception("A distant task stayed out of view in single-line mode.");

            SelectLayoutRow("leaf:180:same-id");
            taskSurface.TestScrollTo(0,0);
            collapsedTasks.UnionWith(new[]{1L,178L,179L,180L});
            await ToggleLayout(false,"leaf:180:same-id");
            if(!AncestorsExpanded(tasks.SelectedNode) || FindRefreshNode("task:1").IsExpanded || !collapsedTasks.Contains(178L))
                throw new Exception("Switching to the tree did not reveal just the selected branch without changing its saved collapse preference.");
            await ToggleLayout(true,"leaf:180:same-id");
            await ToggleLayout(false,"leaf:180:same-id");

            SelectLayoutRow("task:178");
            await ToggleLayout(true,"task:178");
            if(FindRefreshNode("task:179")!=null)throw new Exception("The selected parent exception exposed other parent rows.");
            await ReadVisibility(true);
            AssertLayoutSelection("task:178");
            SelectLayoutRow("task:180");
            await ReadVisibility();
            if(FindRefreshNode("task:178")!=null)throw new Exception("A former selection stayed pinned in single-line mode.");
            await ToggleLayout(false,"task:180");
        }finally{singleLine.CheckedChanged-=changed;taskSurface.ClearSelection();collapsedTasks.Clear();}
        Console.WriteLine("PASS checkbox switches preserve exact task, parent and outstanding selection and reveal the rendered row across scroll, collapsed ancestors, identical item IDs and refresh.");
    }
    internal async Task TestLayoutFiltering(VisibilityApi api) {
        var failures=new List<string>();
        simpleMode=false;search.Text="";displayTasks=displayOutstanding=true;SetDisplayStatuses(displayStates);
        visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));collapsedTasks.Clear();
        singleLine.Checked=false;ApplyTaskTreeLayout();await ReadVisibility();
        SelectLayoutRow("task:178");
        singleLine.Checked=true;await ChangeTaskTreeLayout();
        AssertLayoutSelection("task:178");
        search.Text="Identical item title";await ReadVisibility(false,true);
        taskSurface.TestKey(Keys.Control|Keys.A);
        if(tasks.Nodes.Count!=2 || SelectedActionNodes().Count!=2 || SelectedActionNodes().Any(node=>node.Tag is long) ||
            searchMatchedCount!=tasks.Nodes.Count)failures.Add("A previously selected parent leaked into a flat search and Ctrl+A.");
        taskSurface.ClearSelection();search.Text="";await ReadVisibility(false,true);
        SelectLayoutRow("task:180");visiblePriorities.Remove(7);await ReadVisibility();
        if(FindRefreshNode("task:180")!=null || FindRefreshNode("leaf:180:same-id")==null)
            failures.Add("A selected task bypassed the priority filter when an outstanding item matched.");
        visiblePriorities.Add(7);taskSurface.ClearSelection();await ReadVisibility();
        SelectLayoutRow("leaf:180:same-id");displayOutstanding=false;await ReadVisibility();
        int completions=0,opened=0;taskSurface.CompletionClicked=delegate{completions++;};
        taskSurface.NodeDoubleClicked=delegate{opened++;};
        taskSurface.TestKey(Keys.Space);taskSurface.TestKey(Keys.Enter);
        if(completions!=0 || opened!=0 || tasks.SelectedNode!=null)
            failures.Add("Hiding a selected outstanding item redirected keyboard actions to an unselected task.");
        SelectLayoutRow("task:180");
        taskSurface.TestKey(Keys.Space);taskSurface.TestKey(Keys.Enter);
        if(completions!=1 || opened!=1)failures.Add("A visible, selected row no longer handled keyboard actions.");
        taskSurface.TestSelectionClick(taskSurface.TitleBounds(tasks.SelectedNode),MouseButtons.Left,Keys.Control);
        taskSurface.TestKey(Keys.Space);taskSurface.TestKey(Keys.Enter);
        if(completions!=1 || opened!=1)failures.Add("A Ctrl-deselected item still handled keyboard actions.");
        taskSurface.ClearSelection();displayOutstanding=true;displayTasks=false;
        // Move the branch between two identically named parents. The path and IDs do
        // not change, so the inherited color alone must refresh retained rows.
        var previousParent=api.Tasks[178]["related_tasks"];
        api.Tasks[176]["title"]=api.Tasks[177]["title"];
        localTaskColors[177]="mint";localTaskColors[178]="soft-rose";
        localOutstandingColors[OutstandingAppearanceKey(179,"same-id")]="lavender";
        api.Tasks[178]["related_tasks"]=new Dictionary<string,object>{{"parenttask",new[]{new Dictionary<string,object>{{"id",177}}}}};
        await ReadVisibility();
        Func<long,string> leafColor=id=>((OutstandingLeaf)FindRefreshNode("leaf:"+id+":same-id").Tag).EffectiveColorKey;
        if(leafColor(180)!="mint" || leafColor(179)!="lavender")
            failures.Add("The first flat layout after moving a branch used stale inherited colors.");
        api.Tasks[178]["related_tasks"]=previousParent;await ReadVisibility(true);
        if(leafColor(180)!="soft-rose" || leafColor(179)!="lavender")
            failures.Add("A background refresh between identically named ancestors lost inherited or local colors.");
        localTaskColors.Clear();localOutstandingColors.Clear();displayTasks=true;singleLine.Checked=false;ApplyTaskTreeLayout();
        if(failures.Count>0)throw new Exception(String.Join(Environment.NewLine,failures));
        Console.WriteLine("PASS filtered flat selection, keyboard targets, and inherited local colors.");
    }
    void SelectLayoutRow(string key) {
        var row=FindRefreshNode(key);var bounds=taskSurface.NodeBounds(row);
        if(bounds.IsEmpty)throw new Exception("Could not find the selection fixture "+key);
        taskSurface.TestScrollTo(0,taskSurface.ScrollOffset.Y+bounds.Top);
        taskSurface.TestSelectionClick(taskSurface.TitleBounds(row),MouseButtons.Left,Keys.None);
        AssertLayoutSelection(key);
    }
    async Task ToggleLayout(bool flat,string key) {
        int previousLoad=taskLoadVersion;singleLine.Checked=flat;
        for(int i=0;busy && i<200;i++)await Task.Delay(10);
        if(busy || taskLoadVersion!=previousLoad+1 || tasks.SingleLinePaths!=flat || status.Text.StartsWith("操作失败"))
            throw new Exception("The checkbox did not complete its layout change.");
        AssertLayoutSelection(key);
    }
    void AssertLayoutSelection(string key) {
        var node=tasks.SelectedNode;
        if(RefreshNodeKey(node)!=key || !taskSurface.IsSelected(node) ||
            !taskSurface.ClientRectangle.IntersectsWith(taskSurface.NodeBounds(node)))
            throw new Exception("Layout did not retain and reveal "+key+" (selected "+RefreshNodeKey(node)+", offset "+taskSurface.ScrollOffset+").");
    }
    internal async Task TestExpiryRefresh(VisibilityApi api) {
        // Drive real timer ticks manually. No watcher, database or live server is started.
        autoRefreshInitialized=true;autoRefreshDatabaseRetryAfterUtc=DateTime.MaxValue;
        SetDisplayStatuses(new[]{"to-do"});completedHideDelayMinutes=5;
        visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));
        api.Tasks[3]["done"]=true;RememberTaskCompletion(4,true);await ReadVisibility();
        if(FindRefreshNode("task:4")==null)throw new Exception("Missing task during completion grace period.");
        recentlyCompletedTasks[4]=DateTime.UtcNow.AddMinutes(-6);completedHideRefreshAfterUtc=DateTime.UtcNow.AddMinutes(-1);
        SignalAutoRefreshChange();autoRefreshLastSignalUtc=DateTime.UtcNow.AddSeconds(-1);
        var gate=api.HoldProjectReads=new TaskCompletionSource<bool>();
        int before=api.ProjectReads;
        fixtureMouseButtons=MouseButtons.Left;
        fixtureMousePosition=new Point(Bounds.Right+10,Bounds.Bottom+10);
        if(AutoRefreshInteractionActive())throw new Exception("Dragging in a different application blocked synchronization.");
        fixtureMousePosition=new Point(Bounds.Left+10,Bounds.Top+10);
        AutoRefreshTimerTick(null,EventArgs.Empty);
        if(!AutoRefreshInteractionActive() || api.ProjectReads!=before || !AutoRefreshPending || AutoRefreshInProgress)
            throw new Exception("A mouse gesture did not defer a pending background refresh.");
        fixtureMouseButtons=MouseButtons.None;
        for(int tick=0;tick<3;tick++)AutoRefreshTimerTick(null,EventArgs.Empty);
        int starts=api.ProjectReads-before;
        api.HoldProjectReads=null;gate.SetResult(true);
        for(int i=0;i<200 && (AutoRefreshInProgress || AutoRefreshPending);i++)await Task.Delay(10);
        if(starts!=1 || api.ProjectReads!=before+1 || AutoRefreshPending || AutoRefreshInProgress || FindRefreshNode("task:4")!=null)
            throw new Exception("Completion expiry and a database change launched competing loads: "+starts+" simultaneous project reads.");
        int reads=api.ProjectReads;
        completedHideRefreshAfterUtc=DateTime.UtcNow.AddMinutes(-1);
        AutoRefreshTimerTick(null,EventArgs.Empty);
        if(api.ProjectReads!=reads || completedHideRefreshAfterUtc!=DateTime.MaxValue)
            throw new Exception("A timer-only expiry reloaded unchanged data.");
        Console.WriteLine("PASS mouse gestures defer pending updates; slow database refresh coalesces completion deadlines and repeated ticks; timer-only expiry uses the cached snapshot.");
    }
    internal async Task TestEmptyDataTransitions(VisibilityApi api) {
        api.Tasks.Clear();
        api.Notes.Clear();
        search.Text="";
        visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));
        displayTasks=displayOutstanding=true;
        SetDisplayStatuses(displayStates);
        foreach(bool compact in new[]{false,true}) {
            simpleMode=compact;
            foreach(bool flat in new[]{false,true}) {
                singleLine.Checked=flat;tasks.SingleLinePaths=flat;
                await ReadVisibility();
                if(tasks.Nodes.Count!=0 || taskSurface.ContentExtent.Height>4 || taskSurface.ScrollOffset!=Point.Empty ||
                    !status.Text.Contains("没有匹配事项"))throw new Exception("Empty API result retained rows, scrolling or lost its status");
                api.Tasks.Add(new Dictionary<string,object>{{"id",9001L},{"title","Task arriving after empty state"},{"done",false},{"priority",3},{"comment_count",0}});
                await ReadVisibility();
                if(tasks.Nodes.Count!=1 || taskSurface.NodeBounds(tasks.Nodes[0]).IsEmpty || simpleEmpty.Visible)
                    throw new Exception("A task arriving after an empty API response was covered or not rendered");
                api.Tasks.Clear();
                await ReadVisibility();
                if(tasks.Nodes.Count!=0 || taskSurface.ContentExtent.Height>4)
                    throw new Exception("Returning to an empty API result retained the previous task row");
            }
        }
        Console.WriteLine("PASS empty API results and new-task/empty transitions in full, compact, tree and flat views.");
    }
    internal async Task TestVisibility(VisibilityApi api) {
        await ReadVisibility();
        if(SimpleTaskNodes(tasks.Nodes).Count()!=210 || api.TaskPages!=3 || !HasVisibleLeaf("child-leaf"))throw new Exception("Task/comment pagination dropped entries.");
        Console.WriteLine("PASS: all 210 tasks and nested outstanding rows are loaded across three task pages.");
        var failures=new List<string>();
        showCompleted.Checked=false;await ReadVisibility();
        if(!HasVisibleLeaf("done-owner-leaf"))failures.Add("Hiding completed tasks also hides their unfinished outstanding items and their parent context.");
        showCompleted.Checked=true;search.Text="Needle";await ReadVisibility();
        if(!HasVisibleLeaf("child-leaf") || !tasks.Nodes.Find("1",true).Any())failures.Add("Searching outstanding text loses the item and its task ancestors.");
        search.Text="";showCompleted.Checked=false;visiblePriorities.Clear();visiblePriorities.Add(2);await ReadVisibility();
        if(!HasVisibleLeaf("done-owner-leaf") || !HasVisibleLeaf("child-leaf"))failures.Add("A matching outstanding priority is lost when its owner is completed.");
        if(failures.Count>0)throw new Exception(String.Join(Environment.NewLine,failures));
        ExpectTaskIds(1,2,10);
        if(HasVisibleLeaf("root-leaf"))throw new Exception("An unrelated-priority leaf leaked into the filtered tree.");
        Console.WriteLine("PASS: unfinished outstanding entries retain completed parents; outstanding search and priority filters preserve ancestors without unrelated siblings.");
        foreach(bool simple in new[]{false,true}) {
            simpleMode=simple;visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));showCompleted.Checked=true;search.Text="";
            await ReadVisibility();
            foreach(var node in OutstandingDescendants(tasks.Nodes))if(taskSurface.NodeBounds(node).IsEmpty)throw new Exception("An expanded tree entry has no rendered row.");
            var parent=tasks.Nodes.Find("1",true).Single();parent.Collapse();
            api.AddNote(10,"done-owner-leaf","Updated pending",2,false);
            await ReadVisibility(true);
            if(tasks.Nodes.Find("1",true).Single().IsExpanded)throw new Exception("Background refresh discarded intentional collapse state.");
            parent=tasks.Nodes.Find("1",true).Single();parent.Expand();
            api.AddNote(2,"child-leaf","Needle updated",2,false);
            await ReadVisibility(true);
            if(!HasVisibleLeaf("child-leaf") || !tasks.Nodes.Find("1",true).Single().IsExpanded)throw new Exception("Outstanding update lost an entry or expanded branch.");
            showCompleted.Checked=false;search.Text="Needle";await ReadVisibility();ExpectTaskIds(1,2);
            if(HasVisibleLeaf("root-leaf") || HasVisibleLeaf("done-owner-leaf"))throw new Exception("Search kept unrelated outstanding rows.");
            singleLine.Checked=true;tasks.SingleLinePaths=true;await ReadVisibility();
            if(tasks.Nodes.Count!=1 || !(tasks.Nodes[0].Tag is OutstandingLeaf) || ((OutstandingLeaf)tasks.Nodes[0].Tag).Id!="child-leaf")throw new Exception("Flat search lost a matching leaf or retained unmatched ancestors as rows.");
            search.Text="";visiblePriorities.Clear();visiblePriorities.Add(2);await ReadVisibility();
            if(tasks.Nodes.Count!=2 || !HasVisibleLeaf("done-owner-leaf"))throw new Exception("Flat priority filter dropped matching outstanding entries.");
            singleLine.Checked=false;tasks.SingleLinePaths=false;
        }
        simpleMode=false;search.Text="";visiblePriorities.Clear();visiblePriorities.UnionWith(Enumerable.Range(0,10));showCompleted.Checked=false;
        api.AddNote(10,"done-owner-leaf","Finished pending",2,true);await ReadVisibility();
        if(HasVisibleLeaf("done-owner-leaf") || tasks.Nodes.Find("10",true).Any())throw new Exception("An entirely completed branch should remain hidden.");
        completedHideDelayMinutes=5;RememberOutstandingCompletion(10,"done-owner-leaf",true);await ReadVisibility();
        if(!HasVisibleLeaf("done-owner-leaf"))throw new Exception("A newly completed outstanding item lost its grace period because its owner is completed.");
        recentlyCompletedOutstanding[OutstandingCompletionKey(10,"done-owner-leaf")]=DateTime.UtcNow.AddMinutes(-6);await ReadVisibility();
        if(HasVisibleLeaf("done-owner-leaf"))throw new Exception("Expired completion grace period retained a leaf.");
        showCompleted.Checked=true;await ReadVisibility();if(!HasVisibleLeaf("done-owner-leaf"))throw new Exception("Show completed did not restore the branch.");
        visiblePriorities.Clear();await ReadVisibility();if(tasks.Nodes.Count!=0)throw new Exception("Empty priority selection should show no rows.");
        Console.WriteLine("PASS: full/simple shared tree, rendered rows, flat search, completion grace period, explicit filters and repeated background updates preserve correct entries and expansion state.");
    }
}
internal static class FloatingVisibilityTests {
    [STAThread] static int Main(){
        Application.EnableVisualStyles();var api=new VisibilityApi();int result=0;
        using(var app=new FloatingWindow(AppDomain.CurrentDomain.BaseDirectory,api)){
            app.Shown+=async delegate{try{await app.TestSearchCounters(api);api.TaskPages=api.CommentReads=0;await app.TestVisibility(api);await app.TestStatusFilters(api);await app.TestRowTypeFilters();await app.TestNewChildrenAndLegacyLists(api);await app.TestLayoutSelection(api);await app.TestLayoutFiltering(api);await app.TestEmptyDataTransitions(api);}catch(Exception ex){Console.Error.WriteLine(ex);result=1;}finally{app.Close();}};
            Application.Run(app);
        }
        if(result==0) {
            var timerApi=new VisibilityApi();
            using(var timerApp=new FloatingWindow(AppDomain.CurrentDomain.BaseDirectory,timerApi,false)){
                timerApp.Shown+=async delegate{try{await timerApp.TestExpiryRefresh(timerApi);}catch(Exception ex){Console.Error.WriteLine(ex);result=1;}finally{timerApp.Close();}};
                Application.Run(timerApp);
            }
        }
        return result;
    }
}
'
$harness=Join-Path $testRoot 'FloatingVisibilityTests.cs'
[IO.File]::WriteAllText($harness,$source,[Text.UTF8Encoding]::new($false))
$compiler=Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
$binary=Join-Path $testRoot 'FloatingVisibilityTests.exe'
# WinForms reports global mouse buttons, even while a different app has focus.
# Substitute only that external input in the temporary test assembly. Leave the
# real interaction guard, timer and every in-flight refresh check intact.
$refreshCopy=Join-Path $testRoot 'FloatingAutoRefresh.cs'
$refreshText=[IO.File]::ReadAllText((Join-Path $PSScriptRoot 'FloatingAutoRefresh.cs'))
if(([regex]::Matches($refreshText,'Control\.MouseButtons')).Count -ne 1){throw 'Expected one desktop mouse state read in FloatingAutoRefresh.cs.'}
[IO.File]::WriteAllText($refreshCopy,$refreshText.Replace('Control.MouseButtons','fixtureMouseButtons').Replace('Control.MousePosition','fixtureMousePosition'),[Text.UTF8Encoding]::new($true))
$sources=@(Get-ChildItem -LiteralPath $PSScriptRoot -Filter 'Floating*.cs' | Where-Object Name -ne 'FloatingAutoRefresh.cs' | ForEach-Object FullName)
$sources+=$refreshCopy
& $compiler /nologo /target:exe /platform:x64 /optimize+ /main:FloatingVisibilityTests /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Net.Http.dll /reference:System.Web.Extensions.dll /reference:System.Web.dll ('/out:'+$binary) @sources $harness
if($LASTEXITCODE -ne 0){throw 'Visibility test compilation failed.'}
$stdout=Join-Path $testRoot 'results.txt';$stderr=Join-Path $testRoot 'errors.txt'
$process=Start-Process -FilePath $binary -WindowStyle Hidden -PassThru -RedirectStandardOutput $stdout -RedirectStandardError $stderr
if(!$process.WaitForExit(60000)){ $process.Kill();throw 'Visibility test timed out.' }
$process.WaitForExit();$process.Refresh()
Get-Content -LiteralPath $stdout
if((Get-Item -LiteralPath $stderr).Length -gt 0){Get-Content -LiteralPath $stderr;throw 'Visibility test failed'}
Write-Output ('Results: '+$stdout)

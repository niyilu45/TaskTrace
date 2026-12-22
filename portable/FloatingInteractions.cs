// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Collections;
using System.Collections.Generic;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Net;
using System.Net.Http;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Windows.Forms;

// Paint the drop mark after the native tree paints; the mark also works in simple mode.
internal sealed partial class TaskTreeView : TreeView {
    internal TreeNode DropNode;
    internal int DropZone;
    internal bool Dropping;
    internal Action<TreeNode> CompletionClicked;
    internal Action<TreeNode> NodeDoubleClicked;
    readonly ImageList completionImages=CreateCompletionImages();
    TreeNode pressedCompletionNode;
    bool swallowCompletionUp;

    internal TaskTreeView() {
        DoubleBuffered=true;
        CheckBoxes=false;
        StateImageList=completionImages;
    }
    static ImageList CreateCompletionImages() {
        var images=new ImageList {ColorDepth=ColorDepth.Depth32Bit,ImageSize=new Size(16,16),TransparentColor=Color.Transparent};
        images.Images.Add(new Bitmap(16,16));
        foreach(var state in new[]{System.Windows.Forms.VisualStyles.CheckBoxState.UncheckedNormal,System.Windows.Forms.VisualStyles.CheckBoxState.CheckedNormal}) {
            var bitmap=new Bitmap(16,16,System.Drawing.Imaging.PixelFormat.Format32bppArgb);
            using(var canvas=Graphics.FromImage(bitmap)) {canvas.Clear(Color.Transparent);CheckBoxRenderer.DrawCheckBox(canvas,new Point(1,1),state);}
            images.Images.Add(bitmap);
        }
        return images;
    }
    internal void SyncCompletionState(TreeNode node) {
        if(node==null)return;
        var leaf=node.Tag as FloatingWindow.OutstandingLeaf;
        node.StateImageIndex=(node.Tag is long || leaf!=null) && SingleLinePaths?0:node.Tag is long?(node.Checked?2:1):leaf!=null?(leaf.Done?2:1):0;
        foreach(TreeNode child in node.Nodes)SyncCompletionState(child);
    }
    internal void SyncCompletionStates() {foreach(TreeNode node in Nodes)SyncCompletionState(node);}
    internal Rectangle CompletionVisualBounds(TreeNode node) {
        if(node==null || node.TreeView!=this || !node.IsVisible)return Rectangle.Empty;
        if(SingleLinePaths && (node.Tag is long || node.Tag is FloatingWindow.OutstandingLeaf))return new Rectangle(4,node.Bounds.Top,18,node.Bounds.Height);
        int y=node.Bounds.Top+node.Bounds.Height/2,left=-1,right=-1;
        for(int x=0;x<ClientSize.Width;x++) {
            var hit=HitTest(x,y);
            if(hit.Node==node && (hit.Location&TreeViewHitTestLocations.StateImage)!=0) {if(left<0)left=x;right=x;}
            else if(left>=0)break;
        }
        return left<0?Rectangle.Empty:new Rectangle(left,node.Bounds.Top,right-left+1,node.Bounds.Height);
    }
    TreeNode CompletionNodeAt(Point point) {
        if(SingleLinePaths && point.X>=4 && point.X<22) {
            for(var node=TopNode;node!=null;node=node.NextVisibleNode)if((node.Tag is long || node.Tag is FloatingWindow.OutstandingLeaf) && CompletionVisualBounds(node).Contains(point))return node;
        }
        var hit=HitTest(point);
        return hit.Node!=null && !SingleLinePaths && (hit.Node.Tag is long || hit.Node.Tag is FloatingWindow.OutstandingLeaf) && (hit.Location&TreeViewHitTestLocations.StateImage)!=0?hit.Node:null;
    }
    internal Rectangle CompletionBounds(TreeNode node) {return CompletionVisualBounds(node);}
    bool HandleCompletionMessage(ref Message message) {
        const int LeftDown=0x201,LeftUp=0x202,LeftDoubleClick=0x203,MouseMove=0x200,CaptureChanged=0x215;
        if(message.Msg==CaptureChanged){pressedCompletionNode=null;swallowCompletionUp=false;return false;}
        if(!Enabled || (message.Msg!=LeftDown && message.Msg!=LeftUp && message.Msg!=LeftDoubleClick && message.Msg!=MouseMove))return false;
        long coordinates=message.LParam.ToInt64();
        var point=new Point(unchecked((short)(coordinates&0xffff)),unchecked((short)((coordinates>>16)&0xffff)));
        if(message.Msg==LeftDown || message.Msg==LeftDoubleClick) {
            var node=CompletionNodeAt(point);if(node==null)return false;
            Focus();SelectedNode=node;pressedCompletionNode=message.Msg==LeftDown?node:null;swallowCompletionUp=true;Capture=true;
            return true;
        }
        if(message.Msg==MouseMove && swallowCompletionUp)return true;
        if(message.Msg==LeftUp && swallowCompletionUp) {
            var node=pressedCompletionNode;pressedCompletionNode=null;swallowCompletionUp=false;Capture=false;
            if(node!=null && CompletionNodeAt(point)==node && CompletionClicked!=null)CompletionClicked(node);
            return true;
        }
        return false;
    }
    bool HandleTaskDoubleClick(ref Message message) {
        if(message.Msg!=0x203 || !Enabled)return false;
        long coordinates=message.LParam.ToInt64();
        var point=new Point(unchecked((short)(coordinates&0xffff)),unchecked((short)((coordinates>>16)&0xffff)));
        var node=GetNodeAt(point);if(node==null)return false;
        Focus();SelectedNode=node;
        if(NodeDoubleClicked!=null)NodeDoubleClicked(node);
        return true;
    }
    protected override void OnKeyDown(KeyEventArgs e) {
        if(e.KeyCode==Keys.Space && Enabled && SelectedNode!=null && (SelectedNode.Tag is long || SelectedNode.Tag is FloatingWindow.OutstandingLeaf)) {
            e.Handled=true;e.SuppressKeyPress=true;if(CompletionClicked!=null)CompletionClicked(SelectedNode);return;
        }
        base.OnKeyDown(e);
    }
    protected override void WndProc(ref Message message) {
        bool repaintAfterScroll=message.Msg==0x114 || message.Msg==0x20E;
        if(HandleCompletionMessage(ref message)) return;
        if(HandleSimpleImageMessage(ref message)) return;
        if(HandleTaskDoubleClick(ref message)) return;
        if(HandleWindowDragMessage(ref message)) return;
        base.WndProc(ref message);
        if(repaintAfterScroll) {
            // Native TreeView does not reliably invalidate owner-drawn labels after horizontal
            // scrolling. Repaint now so text and clickable markers move without requiring a click.
            Invalidate();Update();
        }
        if(message.Msg != 0xF || !Dropping) return;
        using(var canvas = CreateGraphics()) using(var pen = new Pen(Color.FromArgb(36,94,210), 2)) {
            if(DropNode == null) canvas.DrawLine(pen, 8, ClientSize.Height-3, ClientSize.Width-8, ClientSize.Height-3);
            else {
                var bounds = DropNode.Bounds;
                int left = Math.Max(4, bounds.Left-2), right = Math.Max(left+4, ClientSize.Width-6);
                if(DropZone == 0) canvas.DrawRectangle(pen, left, bounds.Top, right-left, bounds.Height);
                else { int y = DropZone < 0 ? bounds.Top : bounds.Bottom; canvas.DrawLine(pen, left, y, right, y); }
            }
        }
    }
    protected override void Dispose(bool disposing) {if(disposing){completionImages.Dispose();DisposeDisplayFonts();}base.Dispose(disposing);}
}

internal sealed partial class FloatingWindow {
    readonly CheckBox prioritySort = new CheckBox {Text="按优先级",AutoSize=true,Padding=new Padding(0,6,0,0)};
    Dictionary<long,Dictionary<string,object>> taskCache = new Dictionary<long,Dictionary<string,object>>();
    Dictionary<long,long> taskParents = new Dictionary<long,long>();
    Dictionary<long,double> taskOrder = new Dictionary<long,double>();
    long taskViewId;
    bool dragging;
    TreeNode dropHover;
    DateTime dropHoverSince, scrollSince;
    sealed class DropPlan { public long TaskId, ParentId, BeforeId, TargetId; public string ItemId, BeforeItemId, Message; }

    static int PriorityNumber(Dictionary<string,object> task) {
        object value; long raw = task.TryGetValue("priority",out value) ? Convert.ToInt64(value) : 0;
        return raw >= 1 && raw <= 10 ? 10-(int)raw : 9;
    }
    static string TaskStatusValue(Dictionary<string,object> task) {
        object value;
        string status=task!=null && task.TryGetValue("status",out value)?Convert.ToString(value):"";
        if(status=="to-do" || status=="doing" || status=="done" || status=="hold")return status;
        return task!=null && task.ContainsKey("done") && Convert.ToBoolean(task["done"])?"done":"to-do";
    }
    static string TaskStatusText(string value) {
        return value=="doing"?"进行中":value=="done"?"已完成":value=="hold"?"暂停":"待办";
    }
    void InitializeInteractions() {
        tasks.PriorityClicked += async delegate(TreeNode node) {
            if(busy || closing || dragging || node == null || (!(node.Tag is long) && !(node.Tag is OutstandingLeaf)) || node.TreeView != tasks)return;
            tasks.SelectedNode=node;hoverTimer.Stop();progressTip.Hide(tasks);
            await ShowPriority();
        };
        tasks.SetSimpleImageLinks(true);
        InitializeCompletion();
        InitializePriorityFilter();
        var menu=new ContextMenuStrip();
        var selectionSummary=menu.Items.Add("已选中 1 项");selectionSummary.Enabled=false;
        menu.Items.Add(CreatePriorityFilterMenuItem());
        var expandSelected=menu.Items.Add("全部展开",null,delegate{SetSelectedBranchesExpanded(true);});
        var collapseSelected=menu.Items.Add("全部收起",null,delegate{SetSelectedBranchesExpanded(false);});
        expandSelected.ToolTipText="展开选中任务及其全部下级；仅作用于当前筛选范围。";
        collapseSelected.ToolTipText="收起选中任务及其全部下级；仅作用于当前筛选范围。";
        var setPriority=menu.Items.Add("设置优先级…",null,async delegate{await ShowPriority();});
        var batchPriority=CreateBatchPriorityMenu();menu.Items.Add(batchPriority);
        var setAppearance=CreateAppearanceMenuItem();menu.Items.Add(setAppearance);
        var completion=CreateStateMenu();menu.Items.Add(completion);
        var progressMenu=CreateProgressMenu();menu.Items.Add(progressMenu);
        var setReminder=menu.Items.Add("设置提醒…",null,delegate{ShowReminderForSelected();});
        var images=menu.Items.Add("查看图片…",null,async delegate{await ShowSelectedImages();});
        var outstanding=menu.Items.Add("管理遗留事项…",null,delegate {long id=SelectedTaskId();if(id>0)ShowOutstanding(id);});
        var toRoot=menu.Items.Add("移为顶层任务",null,async delegate{long id=SelectedTaskId();if(id>0)await ExecuteDrop(new DropPlan{TaskId=id,ParentId=0,BeforeId=0,Message="移为顶层任务"});});
        menu.Opening+=delegate(object sender,System.ComponentModel.CancelEventArgs e){
            e.Cancel=busy;var selection=SelectedActionNodes();int count=selection.Count;bool single=count==1;var node=single?selection[0]:null;
            selectionSummary.Visible=count>1;selectionSummary.Text="已选中 "+count+" 项";
            expandSelected.Enabled=collapseSelected.Enabled=CanSetSelectedBranchesExpanded();
            setPriority.Visible=count<=1;setPriority.Enabled=single;batchPriority.Visible=count>1;
            RefreshAppearanceMenu(setAppearance);progressMenu.Enabled=count>0;RefreshStateMenu(completion);
            setReminder.Visible=images.Visible=outstanding.Visible=toRoot.Visible=count<=1;
            setReminder.Enabled=images.Enabled=outstanding.Enabled=single;
            toRoot.Enabled=single&&node.Tag is long&&taskParents.ContainsKey((long)node.Tag);
        };
        InitializeUndo(menu);
        tasks.ContextMenuStrip=menu;
        tasks.NodeMouseClick+=delegate(object sender,TreeNodeMouseClickEventArgs e){if(e.Button==MouseButtons.Right)tasks.SelectedNode=e.Node;};
        tasks.AllowDrop=true;
        tasks.ItemDrag+=delegate(object sender,ItemDragEventArgs e){
            var node=e.Item as TreeNode;if(!AllowFloatingItemDrag(node))return;
            dragging=true;timer.Stop();hoverTimer.Stop();progressTip.Hide(tasks);
            try {tasks.DoDragDrop(node,DragDropEffects.Move);} finally {dragging=false;ClearDropMark();timer.Start();}
        };
        tasks.DragEnter+=delegate(object sender,DragEventArgs e){e.Effect=e.Data.GetDataPresent(typeof(TreeNode))?DragDropEffects.Move:DragDropEffects.None;};
        tasks.DragOver+=delegate(object sender,DragEventArgs e){
            var source=e.Data.GetData(typeof(TreeNode)) as TreeNode;var point=tasks.PointToClient(new Point(e.X,e.Y));var target=tasks.GetNodeAt(point);
            if(source!=null && source.Tag is long && target!=null && target.Tag is OutstandingLeaf)target=target.Parent;
            int zone;var plan=ResolveDropPlan(source,target,point.Y,out zone);
            e.Effect=plan==null?DragDropEffects.None:DragDropEffects.Move;
            bool markChanged=tasks.Dropping!=(plan!=null) || tasks.DropNode!=target || tasks.DropZone!=zone;
            tasks.Dropping=plan!=null;tasks.DropNode=target;tasks.DropZone=zone;if(markChanged)tasks.Invalidate();
            string message=plan==null?"此处不能放置（不能形成循环或超过 5 级）":plan.Message;
            if(status.Text!=message)status.Text=message;
            if(target!=dropHover){dropHover=target;dropHoverSince=DateTime.UtcNow;progressTip.Hide(tasks);progressTip.Show(message,tasks,Math.Min(point.X+12,Math.Max(6,tasks.Width-240)),Math.Max(0,point.Y-28),1500);}
            if(target!=null && !target.IsExpanded && (DateTime.UtcNow-dropHoverSince).TotalMilliseconds>700)target.Expand();
            if((DateTime.UtcNow-scrollSince).TotalMilliseconds>180){if(point.Y<24 && tasks.TopNode!=null && tasks.TopNode.PrevVisibleNode!=null)tasks.TopNode=tasks.TopNode.PrevVisibleNode;else if(point.Y>tasks.Height-24 && target!=null && target.NextVisibleNode!=null)target.NextVisibleNode.EnsureVisible();scrollSince=DateTime.UtcNow;}
        };
        tasks.DragLeave+=delegate{ClearDropMark();};
        tasks.DragDrop+=async delegate(object sender,DragEventArgs e){
            var source=e.Data.GetData(typeof(TreeNode)) as TreeNode;var point=tasks.PointToClient(new Point(e.X,e.Y));var target=tasks.GetNodeAt(point);
            if(source!=null && source.Tag is long && target!=null && target.Tag is OutstandingLeaf)target=target.Parent;
            int zone;var plan=ResolveDropPlan(source,target,point.Y,out zone);ClearDropMark();if(plan!=null)await ExecuteDrop(plan);
        };
    }
    const string TaskDragOverviewMessage="请在网页模式概览中拖动改变任务所属关系";
    Action<string> taskDragNotice;
    bool AllowFloatingItemDrag(TreeNode node) {
        if(busy || node==null)return false;
        if(node.Tag is long) {
            hoverTimer.Stop();progressTip.Hide(tasks);progressTip.Hide(taskSurface);
            if(taskDragNotice!=null)taskDragNotice(TaskDragOverviewMessage);
            else MessageBox.Show(this,TaskDragOverviewMessage,"调整任务所属关系",MessageBoxButtons.OK,MessageBoxIcon.Information);
            return false;
        }
        return node.Tag is OutstandingLeaf;
    }
    void SaveSortPreference(){try{File.WriteAllText(Path.Combine(data,"floating-order.json"),json.Serialize(new{priority=prioritySort.Checked,sort=completionSort.ToArray(),showCompletion=showCompletion.Checked}));}catch{}}
    void ClearDropMark(){bool hadMark=tasks.Dropping || tasks.DropNode!=null;tasks.Dropping=false;tasks.DropNode=null;dropHover=null;if(hadMark)tasks.Invalidate();taskSurface.ClearDropMark();progressTip.Hide(tasks);progressTip.Hide(taskSurface);}
    long SelectedTaskId(){var node=tasks.SelectedNode;if(node==null)return 0;if(node.Tag is long)return (long)node.Tag;var leaf=node.Tag as OutstandingLeaf;return leaf==null?0:leaf.TaskId;}
    static int DropZone(TreeNode source,TreeNode target,int y){
        if(target==null)return 0;
        if(source!=null && source.Tag is OutstandingLeaf)return target.Tag is OutstandingLeaf?(y<target.Bounds.Top+target.Bounds.Height/2?-1:1):0;
        int edge=Math.Max(7,(int)Math.Round(target.Bounds.Height*.35));return y<target.Bounds.Top+edge?-1:y>=target.Bounds.Bottom-edge?1:0;
    }
    DropPlan ResolveDropPlan(TreeNode source,TreeNode target,int y,out int zone){
        zone=DropZone(source,target,y);var plan=MakeDropPlan(source,target,zone);
        // The centre means “make child”. Near a depth/cycle boundary, gracefully use the
        // closest sibling position so a normal reorder does not look permanently invalid.
        if(plan==null && source!=null && source.Tag is long && target!=null && target.Tag is long && source!=target && zone==0){
            zone=y<target.Bounds.Top+target.Bounds.Height/2?-1:1;plan=MakeDropPlan(source,target,zone);
        }
        return plan;
    }
    long ParentOf(long id){long parent;return taskParents.TryGetValue(id,out parent)?parent:0;}
    double PositionOf(long id){double value;return taskOrder.TryGetValue(id,out value)&&value>0?value:Double.MaxValue;}
    List<long> ManualSiblings(long parent){return taskCache.Keys.Where(id=>ParentOf(id)==parent).OrderBy(id=>PositionOf(id)).ThenBy(id=>id).ToList();}
    int SubtreeHeight(long id,HashSet<long> visited){if(visited.Count>=5 || !visited.Add(id))return 6;int height=1;foreach(long child in taskCache.Keys.Where(child=>ParentOf(child)==id)){height=Math.Max(height,1+SubtreeHeight(child,visited));if(height>5)break;}visited.Remove(id);return height;}
    bool ValidTaskParent(long id,long parent){var seen=new HashSet<long>();int depth=0;long cursor=parent;while(cursor>0){if(cursor==id || !seen.Add(cursor))return false;depth++;cursor=ParentOf(cursor);if(depth>=5)return false;}return depth+SubtreeHeight(id,new HashSet<long>())<=5;}
    DropPlan MakeDropPlan(TreeNode source,TreeNode target,int zone){
        if(busy || source==null || source.TreeView!=tasks || source==target)return null;
        if(source.Tag is long){
            if(taskViewId==0 || (target!=null && !(target.Tag is long)))return null;
            long id=(long)source.Tag,parent=0,before=0;
            if(target!=null){long anchor=(long)target.Tag;if(zone==0)parent=anchor;else{parent=ParentOf(anchor);if(zone<0)before=anchor;else{var siblings=ManualSiblings(parent).Where(value=>value!=id).ToList();int index=siblings.IndexOf(anchor);if(index>=0 && index+1<siblings.Count)before=siblings[index+1];}}}
            if(!ValidTaskParent(id,parent))return null;
            return new DropPlan{TaskId=id,ParentId=parent,BeforeId=before,Message=(zone==0?(parent==0?"移为顶层任务，放到末尾":"归入“"+TaskTitle(parent)+"”，放到末尾"):(zone<0?"插入任务之前":"插入任务之后"))+(prioritySort.Checked?" · 保存后按手动顺序显示":"")};
        }
        var item=source.Tag as OutstandingLeaf;
        if(item==null || target==null || target.TreeView!=tasks || String.IsNullOrEmpty(item.Id))return null;
        long destination=0;string beforeItem="";var targetItem=target.Tag as OutstandingLeaf;
        if(target.Tag is long)destination=(long)target.Tag;
        else if(targetItem!=null){
            destination=targetItem.TaskId;
            if(String.IsNullOrEmpty(targetItem.Id) || (destination==item.TaskId && targetItem.Id==item.Id))return null;
            if(zone<0)beforeItem=targetItem.Id;
            else {
                // Flat leaves have no parent. The next visible row can be from
                // another task or be out of order due to sorting and filtering.
                SharedList saved;
                var ids=filterDataReady && filterSharedLists.TryGetValue(destination,out saved)
                    ?saved.Items.Select(entry=>entry.Id)
                    :(target.Parent==null?tasks.Nodes:target.Parent.Nodes).Cast<TreeNode>()
                        .Select(node=>node.Tag).OfType<OutstandingLeaf>().Where(leaf=>leaf.TaskId==destination).Select(leaf=>leaf.Id);
                bool found=false;
                foreach(string id in ids){
                    if(destination==item.TaskId && id==item.Id)continue;
                    if(found){beforeItem=id;break;}
                    if(id==targetItem.Id)found=true;
                }
                if(!found)return null;
            }
        }
        if(destination<=0)return null;
        return new DropPlan{TaskId=item.TaskId,TargetId=destination,ItemId=item.Id,BeforeItemId=beforeItem,Message="遗留事项移至“"+TaskTitle(destination)+"”"+(targetItem==null?"末尾":zone<0?"所选项之前":"所选项之后")};
    }
    string TaskTitle(long id){return taskCache.ContainsKey(id)?(string)taskCache[id]["title"]:"任务";}
    bool DropClosing {get{return closing || IsDisposed || Disposing;}}
    static async Task<bool> SubmitOutstandingMove(string targetTitle,Func<bool,Task> send,Func<string,bool> confirm){
        try {await send(false);return true;}
        catch(FloatingApiException e){
            if(e.SessionRenewal || e.Status!=409 || e.Code!=4101)throw;
            if(!confirm(e.Message+"\r\n\r\n目标任务：“"+targetTitle+"”\r\n是否继续移动？"))return false;
        }
        // Retry only this exact request, once. A second conflict needs a new drag.
        await send(true);
        return true;
    }
    async Task ExecuteDrop(DropPlan plan){
        if(plan==null || busy || DropClosing)return;
        SetBusy(true);timer.Stop();
        bool saved=false;
        try {
            if(plan.ItemId!=null){
                string path="/tasks/"+plan.TaskId+"/outstanding/move";
                var body=new{item_id=plan.ItemId,target_task_id=plan.TargetId,before_item_id=plan.BeforeItemId??""};
                if(!await SubmitOutstandingMove(TaskTitle(plan.TargetId),
                    confirmed=>Api("POST",path,body,confirmShare:confirmed),
                    prompt=>!DropClosing && Visible && !selfTest && MessageBox.Show(this,prompt,"确认移动遗留事项",
                        MessageBoxButtons.YesNo,MessageBoxIcon.Warning,MessageBoxDefaultButton.Button2)==DialogResult.Yes && !DropClosing)){
                    if(!DropClosing)status.Text="已取消移动，遗留事项保留在原位置。";
                    return;
                }
            } else {
                await Api("POST","/tasks/"+plan.TaskId+"/move",new{parent_id=plan.ParentId,before_task_id=plan.BeforeId,project_view_id=taskViewId});
                if(DropClosing)return;
                rendering=true;try{prioritySort.Checked=false;SaveSortPreference();}finally{rendering=false;}
            }
            saved=true;
            if(DropClosing)return;
            if(plan.ParentId>0)collapsedTasks.Remove(plan.ParentId);
            var selection=plan.ItemId==null?new TreeNode{Tag=plan.TaskId}:new TreeNode{Tag=new OutstandingLeaf{TaskId=plan.TargetId,Id=plan.ItemId}};
            if(await LoadTasks(revealSelection:selection) && !DropClosing)status.Text="归属和顺序已保存。";
        }catch(Exception e){
            if(DropClosing)return;
            string message=saved?"移动已保存，刷新失败。"+FloatingRefreshFailure(e):FloatingSaveFailure(e);
            Error(e,message);
            if((simpleMode || e is FloatingApiException) && !selfTest && Visible)
                MessageBox.Show(this,message,saved?"刷新失败":"移动失败",MessageBoxButtons.OK,MessageBoxIcon.Warning);
        }finally{if(!DropClosing){SetBusy(false);timer.Start();}}
    }
    sealed class TaskOrderState {
        public long ViewId;
        public Dictionary<long,double> Positions = new Dictionary<long,double>();
    }
    async Task<TaskOrderState> FetchTaskOrder(long projectId,Dictionary<long,Dictionary<string,object>> all) {
        var result=new TaskOrderState();
        var views=await Api("GET","/projects/"+projectId+"/views",null);
        var options=((IEnumerable)views["items"]).Cast<Dictionary<string,object>>().ToList();
        var view=options.FirstOrDefault(item=>Convert.ToString(item["view_kind"])=="list")??options.FirstOrDefault();
        result.ViewId=view==null?0:Convert.ToInt64(view["id"]);
        foreach(var pair in all){object index;if(pair.Value.TryGetValue("index",out index))result.Positions[pair.Key]=Convert.ToDouble(index)*65536.0;}
        if(result.ViewId==0)return result;
        for(int p=1;;p++){
            var positions=await Api("GET","/projects/"+projectId+"/views/"+result.ViewId+"/tasktrace-positions?per_page=100&page="+p,null);
            foreach(Dictionary<string,object> item in (IEnumerable)positions["items"])result.Positions[Convert.ToInt64(item["task_id"])]=Convert.ToDouble(item["position"]);
            if(p>=Convert.ToInt32(positions["total_pages"]))break;
        }
        return result;
    }
    async Task ReadTaskOrder(long projectId,Dictionary<long,Dictionary<string,object>> all) {
        var result=await FetchTaskOrder(projectId,all);taskViewId=result.ViewId;taskOrder=result.Positions;
    }
    List<long> SortTaskIds(List<long> ids,Dictionary<long,Dictionary<string,object>> all){
        if(prioritySort.Checked)return ids.OrderBy(id=>PriorityNumber(all[id])).ThenBy(id=>PositionOf(id)).ThenBy(id=>id).ToList();
        return ids.OrderBy(id=>PositionOf(id)).ThenBy(id=>id).ToList();
    }
    void NumberTasks(List<TreeNode> roots,Dictionary<long,Dictionary<string,object>> all){for(int index=0;index<roots.Count;index++)NumberTask(roots[index],(index+1).ToString(),all,new List<string>());}
    void NumberTask(TreeNode node,string number,Dictionary<long,Dictionary<string,object>> all,List<string> ancestors){
        long id=(long)node.Tag;int priority=PriorityNumber(all[id]);string title=(string)all[id]["title"];
        string current=number+". "+"[P"+priority+"] "+CompletionStatus(TaskStatusText(TaskStatusValue(all[id])),TaskManualCompletion(all[id]),node.Checked)+title;
        var taskNode=node as TaskNode;if(taskNode!=null)taskNode.CurrentTextLength=current.Length;
        node.Text=current+(singleLine.Checked && ancestors.Count>0?TaskTreeView.SingleLineSeparator+String.Join(TaskTreeView.SingleLineSeparator,ancestors):"");
        var nextAncestors=new List<string>{title};nextAncestors.AddRange(ancestors);
        int index=0;foreach(TreeNode child in node.Nodes)if(child.Tag is long)NumberTask(child,number+"."+(++index),all,nextAncestors);
    }
    void RenumberSingleLineNodes(List<TreeNode> nodes){
        for(int index=0;index<nodes.Count;index++){
            var node=nodes[index];var task=node as TaskNode;var leaf=node.Tag as OutstandingLeaf;
            int currentLength=task!=null?task.CurrentTextLength:leaf!=null?leaf.CurrentTextLength:0;
            string current=currentLength>0&&currentLength<=node.Text.Length?node.Text.Substring(0,currentLength):node.Text;
            string path=currentLength>0&&currentLength<node.Text.Length?node.Text.Substring(currentLength):"";
            current=Regex.Replace(current,@"^[0-9]+(?:\.[0-9]+)*\.\s+",(index+1)+". ");
            node.Text=current+path;
            if(task!=null)task.CurrentTextLength=current.Length;else if(leaf!=null)leaf.CurrentTextLength=current.Length;
        }
    }
    async Task SavePersonalPriority(long taskId,int priority,string outstandingId=null) {
        var payload=new Dictionary<string,object>{{"priority",Math.Max(0,Math.Min(9,priority))}};
        if(!String.IsNullOrWhiteSpace(outstandingId))payload["outstanding_id"]=outstandingId;
        Exception uncertain;
        try {await Api("PUT","/tasktrace/tasks/"+taskId+"/priority",payload);return;}
        catch(Exception error) {
            if(String.IsNullOrWhiteSpace(outstandingId) || SaveCancellation.IsCancellationRequested ||
                !UncertainOutstandingResponse(error))throw;
            uncertain=error;
        }
        await Task.Delay(120,SaveCancellation);
        for(int read=0;read<2;read++) {
            if(read>0)await Task.Delay(300,SaveCancellation);
            var current=ReadShared(await OutstandingHistory(taskId));
            if(current.CommentId>0 && current.Items.Any(item=>item.Id==outstandingId && item.Priority==priority)) {
                if(undoRecording)await RefreshUndo();
                return;
            }
        }
        System.Runtime.ExceptionServices.ExceptionDispatchInfo.Capture(uncertain).Throw();
    }
    async Task<SharedList> UpdateOutstandingState(long taskId,string itemId,bool? done,int? priority,OutstandingLeaf displayed=null) {
        if(!done.HasValue && priority.HasValue) {
            await SavePersonalPriority(taskId,priority.Value,itemId);
            return null;
        }
        var shared=ReadShared(await ReadHistory(taskId));
        var item=shared.Items.FirstOrDefault(value=>value.Id==itemId);
        if(item==null)throw new Exception("这条遗留事项已被移动或移除，请刷新后重试。");
        bool changeDone=done.HasValue && item.Done!=done.Value;
        int selectedPriority=priority.HasValue?Math.Max(0,Math.Min(9,priority.Value)):item.Priority;
        if(!changeDone && selectedPriority==item.Priority)return shared;
        if(changeDone) {
            if(displayed!=null && !SameOutstandingState(item,displayed.Done,displayed.CompletedAt))throw new Exception(OutstandingStateConflict);
            item.Done=done.Value;
            item.CompletedAt=item.Done?DateTimeOffset.UtcNow.ToString("o"):null;
        }
        item.Priority=selectedPriority;
        await WriteShared(taskId,shared);
        if(changeDone)RememberOutstandingCompletion(taskId,itemId,done.Value);
        return shared;
    }
    async Task ShowPriority(){
        if(busy || closing)return;var selected=tasks.SelectedNode;long id=SelectedTaskId();var leaf=selected==null?null:selected.Tag as OutstandingLeaf;
        if(id==0 || selected==null || (!(selected.Tag is long) && leaf==null)){status.Text="请先选中一个任务或遗留事项。";return;}
        Point viewport=tasks.NativeScrollPosition();bool saved=false;SetBusy(true);timer.Stop();
        try {
            var current=leaf==null?await Api("GET","/tasks/"+id,null):null;
            string title=leaf==null?(string)current["title"]:OutstandingText(leaf.Html,leaf.NoteHtml,url);int selectedPriority=leaf==null?PriorityNumber(current):leaf.Priority;
            using(var dialog=DpiDialog(new Form{Text="优先级 · "+title,Size=new Size(350,210),MinimumSize=new Size(350,210),Font=Font,TopMost=TopMost,StartPosition=FormStartPosition.CenterParent,ShowInTaskbar=false})){
                var layout=new TableLayoutPanel{Dock=DockStyle.Fill,Padding=new Padding(14),ColumnCount=1,RowCount=3};
                layout.RowStyles.Add(new RowStyle(SizeType.Absolute,44));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,36));layout.RowStyles.Add(new RowStyle(SizeType.Percent,100));
                var choice=new ComboBox{Dock=DockStyle.Fill,DropDownStyle=ComboBoxStyle.DropDownList};for(int value=0;value<=9;value++)choice.Items.Add(PriorityChoiceText(value)+(value==defaultPriority?" · 新增默认":""));choice.SelectedIndex=selectedPriority;
                var save=new Button{Text="保存优先级",AutoSize=true};bool writing=false;
                layout.Controls.Add(new Label{Text=leaf==null?"0 最高，9 最低；当前新增默认 "+defaultPriority+"。按优先级排列时，\r\n同级任务排序，下级任务保留在父任务下。":"0 最高，9 最低；当前新增默认 "+defaultPriority+"。",Dock=DockStyle.Fill});layout.Controls.Add(choice);layout.Controls.Add(save);dialog.Controls.Add(layout);
                save.Click+=async delegate{if(writing)return;writing=true;save.Enabled=false;choice.Enabled=false;try{if(leaf==null)await SavePersonalPriority(id,choice.SelectedIndex);else await UpdateOutstandingState(leaf.TaskId,leaf.Id,null,choice.SelectedIndex);saved=true;writing=false;dialog.Close();}catch(Exception e){MessageBox.Show(dialog,e.Message,"优先级未保存");}finally{writing=false;if(!dialog.IsDisposed){save.Enabled=true;choice.Enabled=true;}}};
                dialog.FormClosing+=delegate(object sender,FormClosingEventArgs e){if(writing)e.Cancel=true;};dialog.ShowDialog(this);
            }
            if(saved){await LoadTasks();tasks.RestoreNativeScroll(viewport);}
        }catch(Exception e){Error(e);}finally{SetBusy(false);timer.Start();}
    }

    async Task<string> UploadOutstandingPictures(long id,List<PastedImage> pictures,string existingBody=null){
        if(pictures.Count==0)return "";
        var retained=new HashSet<string>(ProgressEditorImageKeys(existingBody).Select(AttachmentPath),StringComparer.Ordinal);
        var tags=new List<string>();
        foreach(var picture in pictures){
            if(picture.Id==0)
                picture.Id=await UploadEditorFile(id,picture.Bytes,picture.UploadName(),"image/png");
            if(!retained.Add("/api/v2/tasks/"+id+"/attachments/"+picture.Id))continue;
            tags.Add("<p><img src=\"/api/v1/tasks/"+id+"/attachments/"+picture.Id+"\" alt=\"遗留事项图片\"></p>");
        }
        return String.Join("",tags);
    }
    sealed class OutstandingDraftCache {
        public string Text,NoteHtml,DraftId,Appearance,OriginalAppearance;
        public int Priority;
        public bool RemoveExistingImages,NoteChanged;
        public List<PastedImage> Pictures;
        public PendingItem Original;
    }
    static List<string> ProgressEditorImageKeys(string html) {
        return EditorImageTag.Matches(html??"").Cast<Match>().Select(match=>EditorImageSources(match.Value).FirstOrDefault()??"").ToList();
    }
    // Compare where the images sit as well as which attachments they represent.
    // Strip large previews before normalizing the surrounding markup.
    static string EditorContentLayout(string html) {
        string slots=EditorImageTag.Replace(html??"","<img>");
        return ProgressSnapshotHtml(slots,0,true).Replace("\r\n","\n").Replace("\r","\n");
    }
    static bool SameProgressEditorContent(string left,string right) {
        if(String.Equals(left,right,StringComparison.Ordinal))return true;
        return EditorContentLayout(left)==EditorContentLayout(right) && ProgressEditorImageKeys(left).SequenceEqual(ProgressEditorImageKeys(right),StringComparer.Ordinal);
    }
    static bool SameOutstandingNoteEditorContent(string left,string right) {
        // MSHTML may insert a single BR into an empty editable element when it gains focus.
        // Keep user-entered line breaks in real note content.
        Func<string,string> normalizeEmpty=html=>Regex.IsMatch(html??"",@"^\s*<br\s*/?>\s*$",RegexOptions.IgnoreCase)?"":html;
        return SameProgressEditorContent(normalizeEmpty(left),normalizeEmpty(right));
    }
    static string OutstandingEditorText(string html) {
        string source=OutstandingGalleryTag.Replace(html??"","");
        var paragraph=Regex.Match(source,@"^\s*<p"+EditorTagEnd+@"(?<body>[\s\S]*)</p\s*>\s*$",RegexOptions.IgnoreCase);
        if(paragraph.Success && !Regex.IsMatch(paragraph.Groups["body"].Value,@"</?p\b",RegexOptions.IgnoreCase))source=paragraph.Groups["body"].Value;
        else return Plain(source);
        source=Regex.Replace(source,@"<br\s*/?>","\n",RegexOptions.IgnoreCase);
        source=WebUtility.HtmlDecode(Regex.Replace(source,"<[^>]+>",""));
        return source.Replace("\r\n","\n").Replace("\r","\n").Replace("\n","\r\n");
    }
    static string OutstandingTextHtml(string value) {
        string text=(value??"").Replace("\r\n","\n").Replace("\r","\n");
        return text==""?"":"<p>"+WebUtility.HtmlEncode(text).Replace("\n","<br>")+"</p>";
    }
    static string OutstandingImagesHtml(string html) {
        return String.Join("",OutstandingGalleryTag.Matches(html??"").Cast<Match>().Select(match=>match.Value));
    }
    async void ShowOutstanding(long id,bool nested=false){ await EditOutstanding(id,nested,false); }
    async void ShowOutstandingItem(long id,string itemId){ await EditOutstanding(id,false,false,itemId); }
    async Task EditOutstanding(long id,bool nested,bool verify,string selectedItemId=null){
        if((busy && !nested)||closing)return;var editorEntry=editorWindows.Open(FloatingEditorWindows.OutstandingKey(id,selectedItemId));if(editorEntry==null)return;var owner=Form.ActiveForm??this;bool editParentRequested=false;
        try {
            var shared=ReadShared(await ReadHistory(id));
            using(var dialog=DpiDialog(new Form{Text="遗留事项 · 所有日期共享",Size=new Size(660,820),MinimumSize=new Size(540,680),Font=Font,Icon=this.Icon,TopMost=TopMost,StartPosition=FormStartPosition.CenterParent,ShowInTaskbar=true,MinimizeBox=true,KeyPreview=true})){
                var layout=new TableLayoutPanel{Dock=DockStyle.Fill,Padding=new Padding(12),ColumnCount=1,RowCount=9};
                layout.RowStyles.Add(new RowStyle(SizeType.Percent,34));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,30));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,70));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,52));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,42));layout.RowStyles.Add(new RowStyle(SizeType.Percent,66));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,68));layout.RowStyles.Add(new RowStyle(SizeType.AutoSize));layout.RowStyles.Add(new RowStyle(SizeType.Absolute,44));
                var list=new ListBox{Dock=DockStyle.Fill,HorizontalScrollbar=true,FormattingEnabled=true,AccessibleName="遗留事项清单"};
                list.Format+=delegate(object sender,ListControlConvertEventArgs args){var item=args.ListItem as PendingItem;if(item!=null)args.Value=item.DisplayText(url);};
                var mode=new Label{Text="遗留事项内容 · 新增（支持 Ctrl+V 粘贴图片）",Dock=DockStyle.Fill,TextAlign=ContentAlignment.MiddleLeft,AccessibleName="遗留事项内容说明"};
                var input=new TextBox{Dock=DockStyle.Fill,Multiline=true,ScrollBars=ScrollBars.Vertical,AccessibleName="遗留事项内容",AccessibleDescription="遗留事项内容"};
                var noteEditor=new ProgressHtmlEditor{Dock=DockStyle.Fill,AccessibleName="遗留事项备注，图片直接嵌入正文，双击查看大图"};
                var priority=new ComboBox{Dock=DockStyle.Fill,DropDownStyle=ComboBoxStyle.DropDownList,AccessibleName="遗留事项优先级"};InitializePriorityChoice(priority,defaultPriority);
                var appearance=AppearancePicker(true);
                var priorityRow=new TableLayoutPanel{Dock=DockStyle.Fill,ColumnCount=4,RowCount=1};priorityRow.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,100));priorityRow.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,92));priorityRow.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,112));priorityRow.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,132));
                priorityRow.Controls.Add(new Label{Text="优先级（0 最高，9 最低）",Dock=DockStyle.Fill,TextAlign=ContentAlignment.MiddleLeft,AccessibleName="遗留事项优先级说明"},0,0);priorityRow.Controls.Add(priority,1,0);priorityRow.Controls.Add(new Label{Text="背景色（仅本机）",Dock=DockStyle.Fill,TextAlign=ContentAlignment.MiddleRight,AccessibleName="遗留事项背景色说明"},2,0);priorityRow.Controls.Add(appearance,3,0);
                var previews=new FlowLayoutPanel{Dock=DockStyle.Fill,AutoScroll=true,WrapContents=false};
                var buttons=new FlowLayoutPanel{Dock=DockStyle.Fill,AutoSize=true,AutoSizeMode=AutoSizeMode.GrowAndShrink};
                var bulk=new Button{Text="批量导入…",Dock=DockStyle.Fill,AutoSize=true,MinimumSize=new Size(104,26),Margin=Padding.Empty,AccessibleName="批量导入遗留事项"};var save=new Button{Text="添加一条",AutoSize=true};var fresh=new Button{Text="新增事项",AutoSize=true};var editParent=new Button{Text="编辑所属任务",AutoSize=true};var remove=new Button{Text="删除此遗留事项",AutoSize=true,Enabled=false};var reminder=new Button{Text="设置提醒",AutoSize=true,Enabled=false};var files=new Button{Text="添加图片…",AutoSize=true};var gallery=new Button{Text="查看图片",AutoSize=true};var clearImages=new Button{Text="移除已有图片",AutoSize=true};var recover=new Button{Text="另存为新事项",AutoSize=true,Visible=false};
                buttons.Controls.AddRange(new Control[]{save,fresh,editParent,reminder,files,gallery,remove,clearImages,recover});
                var feedback=new Label{Text="选择一条可编辑；拖动归属和顺序请返回悬浮窗。",Dock=DockStyle.Fill};
                noteEditor.ClipboardFailed+=delegate(object sender,ProgressClipboardErrorEventArgs error){feedback.Text="剪贴板操作失败："+error.Message;};
                int noteImageDoubleClicks=0;
                noteEditor.ImageDoubleClicked+=async delegate(object sender,ProgressEditorImageEventArgs image){noteImageDoubleClicks++;try{await ShowProgressEditorImage(image,dialog,"遗留事项备注图片");}catch(Exception error){feedback.Text="图片预览失败："+error.Message;}};
                var notePopout=new FloatingEditorPopout(noteEditor,dialog,save,feedback,()=> "遗留事项 · "+TaskTitle(id)+" · "+input.Text,input);
                var modeRow=new TableLayoutPanel{Dock=DockStyle.Fill,ColumnCount=2,RowCount=1,Margin=Padding.Empty};modeRow.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,100));modeRow.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,112));modeRow.RowStyles.Add(new RowStyle(SizeType.Percent,100));modeRow.Controls.Add(mode,0,0);modeRow.Controls.Add(bulk,1,0);
                layout.Controls.Add(list);layout.Controls.Add(modeRow);layout.Controls.Add(input);layout.Controls.Add(priorityRow);layout.Controls.Add(notePopout.CreateHeader("遗留事项备注 · 支持粘贴图片、双击查看大图。"));layout.Controls.Add(noteEditor);layout.Controls.Add(previews);layout.Controls.Add(buttons);layout.Controls.Add(feedback);dialog.Controls.Add(layout);
                var uploadedNoteFiles=new Dictionary<string,long>();
                PendingItem openedItem=null;
                string submittedNote=null;int submittedVersion=-1;
                bool unverifiedDraft=false;
                const string draftWarning="无法确认草稿与最新记录是否冲突。输入已保留，请另存为新事项，或放弃草稿后重新编辑。";
                var pictures=new List<PastedImage>();string editingId=null,originalText="",originalHtml="",originalNoteHtml="",originalNoteEditorHtml="",originalAppearance="",draftId=Guid.NewGuid().ToString(),lastCached="";int originalPriority=defaultPriority,originalNoteVersion=0,editorRevision=0;bool writing=false,loading=false,removeExistingImages=false,noteDraftRestored=false,updateDiscarded=false;
                Action disposePreviews=delegate{ClearImageThumbnails(previews);};
                Action renderPreviews=null;renderPreviews=delegate{
                    disposePreviews();
                    if(!removeExistingImages){var existingImages=new List<GalleryImage>();CollectImages(existingImages,originalHtml,"遗留事项图片");foreach(var image in existingImages)AddImageThumbnail(previews,image,dialog,null,delegate(string message){feedback.Text=message;});}
                    foreach(var picture in pictures.ToList()){
                        var image=new GalleryImage{Bytes=picture.Bytes,Caption="待保存的遗留事项图片"};
                        AddImageThumbnail(previews,image,dialog,delegate{if(!writing){pictures.Remove(picture);renderPreviews();feedback.Text="内容尚未保存；自动保存只缓存到 .cache，点击保存后才会正式提交。";}},delegate(string message){feedback.Text=message;});
                    }
                    int existing=removeExistingImages?0:Regex.Matches(originalHtml,@"<img\b",RegexOptions.IgnoreCase).Count;
                    previews.AccessibleName="遗留事项图片缩略图，点击查看大图";clearImages.Enabled=!writing && existing>0;
                };
                Action render=delegate{loading=true;list.Items.Clear();var display=OutstandingDisplayOrder(shared,false);for(int i=0;i<display.Items.Count;i++){display.Items[i].Number=i+1;list.Items.Add(display.Items[i]);}loading=false;};render();
                Func<bool> noteDirty=delegate{return noteEditor.IsPastePending || ((noteDraftRestored || noteEditor.ChangeVersion!=originalNoteVersion) && !SameOutstandingNoteEditorContent(noteEditor.Html,originalNoteEditorHtml));};
                Func<bool> dirty=delegate{return !updateDiscarded && (input.Text!=originalText || noteDirty() || priority.SelectedIndex!=originalPriority || SelectedAppearance(appearance)!=originalAppearance || pictures.Count>0 || removeExistingImages);};
                Func<string> draftKey=delegate{return editingId??"new";};
                // Pasted buffers are immutable. Hash each one once and let removed pictures be collected.
                var pictureHashes=new System.Runtime.CompilerServices.ConditionalWeakTable<byte[],string>();
                Func<string> draftSnapshot=delegate{
                    var images=pictures.Select(picture=>new{picture.Id,picture.UploadId,digest=picture.Bytes==null?"":pictureHashes.GetValue(picture.Bytes,bytes=>{
                        using(var hash=System.Security.Cryptography.SHA256.Create())return Convert.ToBase64String(hash.ComputeHash(bytes));
                    })}).ToArray();
                    return json.Serialize(new{text=input.Text,note=noteEditor.Html,priority=priority.SelectedIndex,appearance=SelectedAppearance(appearance),pictures=images,remove=removeExistingImages,draft=draftId});
                };
                Action cacheOutstanding=delegate{if(!dirty())return;string current=draftSnapshot();if(current==lastCached)return;WriteDraftCache("outstanding",id,draftKey(),new OutstandingDraftCache{
                    Text=input.Text,NoteHtml=noteEditor.Html,DraftId=draftId,Priority=priority.SelectedIndex,
                    Appearance=SelectedAppearance(appearance),RemoveExistingImages=removeExistingImages,Pictures=new List<PastedImage>(pictures),
                    Original=unverifiedDraft?null:openedItem,OriginalAppearance=originalAppearance,NoteChanged=noteDirty()
                });lastCached=current;feedback.Text="草稿已自动缓存到 .cache，内容尚未保存；点击保存后才会正式提交。";};
                Func<bool> mayDiscard=delegate{
                    if(!dirty()){DeleteDraftCache("outstanding",id,draftKey());return true;}
                    if(MessageBox.Show(dialog,"当前修改尚未保存，是否放弃？\r\n\r\n放弃后再次打开会显示最近一次正式保存的内容。","遗留事项",MessageBoxButtons.YesNo,MessageBoxIcon.Question)!=DialogResult.Yes)return false;
                    DeleteDraftCache("outstanding",id,draftKey());return true;
                };
                Action<bool> lockEntry=delegate(bool locked) {
                    buttons.Enabled=list.Enabled=bulk.Enabled=priority.Enabled=appearance.Enabled=!locked;
                    input.ReadOnly=locked;
                    noteEditor.SetReadOnly(locked);
                };
                Func<PendingItem,bool,string,Task> loadEditor=async delegate(PendingItem item,bool restoreDraft,string preparedNote) {
                    if(!editorEntry.ChangeKey(FloatingEditorWindows.OutstandingKey(id,item==null?null:item.Id))) {
                        loading=true;
                        list.SelectedItem=shared.Items.FirstOrDefault(value=>value.Id==editingId);
                        loading=false;
                        return;
                    }
                    loading=true;
                    editorRevision++;
                    lockEntry(true);
                    try {
                        uploadedNoteFiles.Clear();
                        openedItem=item==null?null:item.Copy();
                        submittedNote=null;submittedVersion=-1;
                        unverifiedDraft=false;
                        editingId=item==null?null:item.Id;
                        draftId=Guid.NewGuid().ToString();
                        originalHtml=item==null?"":item.Html;
                        originalNoteHtml=item==null?"":item.NoteHtml??"";
                        originalPriority=item==null?defaultPriority:item.Priority;
                        originalAppearance=item==null?"":LocalOutstandingAppearance(id,item.Id);
                        originalText=OutstandingEditorText(originalHtml);
                        input.Text=originalText;
                        noteEditor.Html=preparedNote??await PrepareOutstandingNoteEditorHtml(id,originalNoteHtml);
                        originalNoteEditorHtml=noteEditor.Html;
                        originalNoteVersion=noteEditor.ChangeVersion;
                        noteDraftRestored=false;
                        priority.SelectedIndex=originalPriority;
                        SelectAppearance(appearance,originalAppearance);
                        pictures.Clear();
                        removeExistingImages=false;
                        recover.Visible=false;
                        save.Text=item==null?"添加一条":"保存修改";
                        remove.Enabled=reminder.Enabled=item!=null;
                        mode.Text=item==null?"遗留事项内容 · 新增（支持 Ctrl+V 粘贴图片）":"遗留事项内容 · 编辑第 "+item.Number+" 条（支持 Ctrl+V 粘贴图片）";
                        lastCached="";
                        var cached=restoreDraft?ReadDraftCache<OutstandingDraftCache>("outstanding",id,draftKey()):null;
                        if(cached!=null) {
                            bool safeDraft=RebaseOutstandingDraft(cached,item,originalNoteEditorHtml,originalAppearance);
                            string cachedText=cached.Text??"";
                            string cachedNote=cached.NoteHtml??originalNoteEditorHtml;
                            string cachedAppearance=NormalizeAppearance(cached.Appearance??"");
                            int cachedPriority=Math.Max(0,Math.Min(9,cached.Priority));
                            var cachedPictures=cached.Pictures??new List<PastedImage>();
                            bool emptyNew=item==null && String.IsNullOrWhiteSpace(cachedText) && SameOutstandingNoteEditorContent(cachedNote,"") && cachedAppearance=="" && cachedPictures.Count==0;
                            bool matchesSaved=cachedText==originalText && cachedPriority==originalPriority && cachedAppearance==originalAppearance && SameOutstandingNoteEditorContent(cachedNote,originalNoteEditorHtml);
                            // An older version could leave a creation draft after the list already
                            // contained that exact item. Keep drafts with additional edits intact.
                            var committed=item==null && !String.IsNullOrWhiteSpace(cached.DraftId)
                                ?shared.Items.FirstOrDefault(value=>value.Id==cached.DraftId):null;
                            bool matchesCommitted=committed!=null && cachedText==OutstandingEditorText(committed.Html) &&
                                cachedPriority==committed.Priority && cachedAppearance==LocalOutstandingAppearance(id,committed.Id) &&
                                SameOutstandingNoteEditorContent(cachedNote,committed.NoteHtml);
                            if((emptyNew || matchesSaved || matchesCommitted) && cachedPictures.Count==0 && !cached.RemoveExistingImages)
                                DeleteDraftCache("outstanding",id,draftKey());
                            else {
                                input.Text=cachedText;
                                noteEditor.Html=cachedNote;
                                noteDraftRestored=true;
                                if(!String.IsNullOrWhiteSpace(cached.DraftId))draftId=cached.DraftId;
                                priority.SelectedIndex=cachedPriority;
                                SelectAppearance(appearance,cachedAppearance);
                                pictures=cachedPictures;
                                removeExistingImages=cached.RemoveExistingImages;
                                lastCached=draftSnapshot();
                                unverifiedDraft=!safeDraft;
                                recover.Visible=unverifiedDraft;
                                feedback.Text=unverifiedDraft?draftWarning:"已恢复 .cache 中的草稿，内容尚未保存；点击保存后才会正式提交。";
                            }
                        }
                        renderPreviews();
                    } finally {loading=false;if(!writing && !dialog.IsDisposed)lockEntry(false);}
                };
                Func<PendingItem,Task> edit=item=>loadEditor(item,true,null);
                list.SelectedIndexChanged+=async delegate{if(loading || writing)return;var selected=list.SelectedItem as PendingItem;if(selected==null || selected.Id==editingId)return;if(!mayDiscard()){loading=true;list.SelectedItem=shared.Items.FirstOrDefault(item=>item.Id==editingId);loading=false;return;}await edit(selected);};
                PendingItem initiallySelected=null;if(!String.IsNullOrEmpty(selectedItemId)){initiallySelected=shared.Items.FirstOrDefault(item=>item.Id==selectedItemId);if(initiallySelected==null)throw new Exception("这条遗留事项已被移动或删除，请刷新后重试。");}if(initiallySelected!=null){loading=true;list.SelectedItem=initiallySelected;loading=false;}await edit(initiallySelected);
                // Reusing a window must read web changes too. Fetch images before touching
                // its controls, then recheck for edits made while the request was in flight.
                bool refreshing=false;
                editorEntry.Reopened=async delegate {
                    if(refreshing || dialog.IsDisposed || loading || writing || dirty())return;
                    refreshing=true;
                    string selectedId=editingId;int revision=editorRevision;
                    try {
                        var latest=ReadShared(await ReadHistory(id));
                        if(dialog.IsDisposed || loading || writing || editorRevision!=revision || editingId!=selectedId || dirty())return;
                        if(latest.Items.Count==shared.Items.Count && latest.Items.Zip(shared.Items,(left,right)=>left.Id==right.Id && SameOutstandingItem(left,right)).All(same=>same))return;
                        var previous=shared.Items.FirstOrDefault(item=>item.Id==selectedId);
                        var selected=latest.Items.FirstOrDefault(item=>item.Id==selectedId);
                        bool changed=selected!=null && (previous==null || !SameOutstandingItem(previous,selected));
                        string prepared=changed?await PrepareOutstandingNoteEditorHtml(id,selected.NoteHtml):null;
                        if(dialog.IsDisposed || loading || writing || editorRevision!=revision || editingId!=selectedId || dirty())return;
                        int top=list.TopIndex;
                        shared=latest;render();
                        loading=true;list.SelectedItem=selected;
                        if(list.Items.Count>0)list.TopIndex=Math.Min(top,list.Items.Count-1);
                        loading=false;
                        if(changed){await loadEditor(selected,false,prepared);feedback.Text="已读取网页中最新保存的遗留事项和备注。";}
                        else if(selectedId!=null && selected==null){recover.Visible=true;feedback.Text="这条遗留事项已被移动或删除；当前内容已保留，可另存为新事项。";}
                    } catch(Exception error){if(!dialog.IsDisposed){Error(error);feedback.Text="读取最新备注失败："+error.Message+"；当前内容已保留。";}}
                    finally{refreshing=false;}
                };
                WarnIfTeamReadOnly(id,dialog,feedback);
                bulk.Click+=async delegate{
                    if(writing)return;
                    writing=true;buttons.Enabled=false;list.Enabled=false;
                    try{
                        int selectedPriority=priority.SelectedIndex;string group=Guid.NewGuid().ToString();
                        using(var importer=new FloatingBulkImportDialog("遗留事项",TaskTitle(id),selectedPriority,10000,Font,async delegate(IList<FloatingBulkLine> lines,Action<int> progress){
                            using(BeginUndoGroup(group))await ImportBulkOutstanding(id,lines,selectedPriority,progress);
                        })){
                            importer.Icon=Icon;importer.TopMost=dialog.TopMost;DpiDialog(importer);importer.FitToWorkArea(Screen.FromControl(dialog).WorkingArea);importer.ShowDialog(dialog);
                            if(importer.HasSaved){shared=ReadShared(await ReadHistory(id));render();loading=true;list.SelectedItem=shared.Items.FirstOrDefault(item=>item.Id==editingId);loading=false;feedback.Text="批量遗留事项已导入；当前编辑内容保持不变。";await RefreshUndo();}
                        }
                    }catch(Exception error){feedback.Text=error.Message;}
                    finally{writing=false;buttons.Enabled=true;list.Enabled=true;}
                };
                fresh.Click+=async delegate{if(writing || !mayDiscard())return;loading=true;list.ClearSelected();loading=false;await edit(null);input.Focus();};
                editParent.Click+=delegate{if(writing || !mayDiscard())return;editParentRequested=true;dialog.Close();};
                recover.Click+=delegate{if(writing || !editorEntry.ChangeKey(FloatingEditorWindows.OutstandingKey(id,null)))return;editingId=null;draftId=Guid.NewGuid().ToString();originalHtml="";originalNoteHtml="";originalText="";originalNoteEditorHtml="";openedItem=null;submittedNote=null;submittedVersion=-1;unverifiedDraft=false;noteDraftRestored=true;originalPriority=defaultPriority;originalAppearance="";priority.SelectedIndex=defaultPriority;SelectAppearance(appearance,"");removeExistingImages=false;save.Text="添加一条";mode.Text="遗留事项内容 · 另存为新事项（输入、备注和待保存图片已保留）";recover.Visible=false;loading=true;list.ClearSelected();loading=false;renderPreviews();};
                clearImages.Click+=delegate{removeExistingImages=true;renderPreviews();feedback.Text="内容尚未保存；自动保存只缓存到 .cache，点击保存后才会正式提交。";};
                files.Click+=delegate{if(writing)return;using(var picker=new OpenFileDialog{Filter="图片|*.png;*.jpg;*.jpeg;*.bmp;*.gif|所有文件|*.*",Multiselect=true}){if(picker.ShowDialog(dialog)!=DialogResult.OK)return;foreach(string path in picker.FileNames)try{using(var image=Image.FromFile(path))using(var stream=new MemoryStream()){image.Save(stream,System.Drawing.Imaging.ImageFormat.Png);pictures.Add(new PastedImage{Bytes=stream.ToArray()});}}catch{feedback.Text="部分文件无法读取，请选择 PNG、JPG、BMP 或 GIF 图片。";}renderPreviews();}};
                gallery.Click+=async delegate{
                    string body=removeExistingImages?OutstandingGalleryTag.Replace(originalHtml??"",""):originalHtml??"";
                    body+=String.Join("",pictures.Select(picture=>"<img src=\"data:image/png;base64,"+Convert.ToBase64String(picture.Bytes)+"\" alt=\"待保存的遗留事项图片\">"));
                    await ShowImageGallery(id,body+(noteEditor.Html??""),dialog,"当前遗留事项（含未保存图片）");
                };
                reminder.Click+=async delegate{if(writing||editingId==null)return;if(dirty()){feedback.Text="请先保存当前内容，再设置提醒。";return;}string selectedId=editingId;reminder.Enabled=false;try{if(await ShowReminderEditor(id,selectedId,dialog)){shared=ReadShared(await ReadHistory(id));render();var selected=shared.Items.FirstOrDefault(item=>item.Id==selectedId);if(selected!=null){loading=true;list.SelectedItem=selected;loading=false;await edit(selected);}feedback.Text="提醒已保存，并已同步到网页模式。";}}catch(Exception e){feedback.Text="提醒未保存："+e.Message;}finally{if(!dialog.IsDisposed)reminder.Enabled=editingId!=null;}};
                Func<bool,Task<bool>> write=async delegate(bool deleting){
                    if(loading || writing || (deleting && editingId==null))return false;
                    if(unverifiedDraft){feedback.Text=draftWarning;recover.Visible=true;return false;}
                    if(!deleting && String.IsNullOrWhiteSpace(input.Text) && pictures.Count==0 && (removeExistingImages || !Regex.IsMatch(originalHtml,@"<img\b",RegexOptions.IgnoreCase))){feedback.Text="请输入内容或添加图片。";return false;}

                    editorRevision++;
                    writing=true;buttons.Enabled=list.Enabled=bulk.Enabled=false;input.ReadOnly=true;
                    string savedDraftKey=draftKey(),continueEditingId=!deleting?editingId:null;bool persisted=false;try{
                        if(!deleting && !await noteEditor.FinishPaste(feedback))return false;
                        lockEntry(true);
                        feedback.Text=deleting?"正在删除遗留事项…":"正在保存遗留事项…";
                        using(BeginFloatingSave()){
                        bool textChanged=OutstandingEditorText(OutstandingTextHtml(input.Text))!=originalText;
                        bool noteChanged=noteDirty();
                        bool priorityChanged=priority.SelectedIndex!=originalPriority;
                        bool appearanceChanged=SelectedAppearance(appearance)!=originalAppearance;
                        if(!deleting && editingId!=null && !textChanged && !noteChanged && pictures.Count==0 && !removeExistingImages){
                            if(priorityChanged){
                                var latest=ReadShared(await OutstandingHistory(id)).Items.FirstOrDefault(item=>item.Id==editingId);
                                if(latest==null)throw new Exception("这条事项已被移动或移除，请刷新后重试。");
                                int selected=MergeOutstandingField(originalPriority,priority.SelectedIndex,latest.Priority);
                                if(selected!=latest.Priority)await SavePersonalPriority(id,selected,editingId);
                                originalPriority=openedItem.Priority=selected;
                                var local=shared.Items.FirstOrDefault(item=>item.Id==editingId);if(local!=null)local.Priority=originalPriority;
                            }
                            if(appearanceChanged){SetLocalOutstandingAppearance(id,editingId,SelectedAppearance(appearance));originalAppearance=SelectedAppearance(appearance);}
                            persisted=true;
                            DeleteDraftCache("outstanding",id,savedDraftKey);render();loading=true;list.SelectedItem=shared.Items.FirstOrDefault(item=>item.Id==editingId);loading=false;feedback.Text="本机优先级和背景色已保存，不会同步给协作成员。";return true;
                        }
                        var current=ReadShared(await OutstandingHistory(id));var existing=current.Items.FirstOrDefault(item=>item.Id==(editingId??draftId));
                        if(editingId!=null && existing==null)throw new Exception("这条事项已被移动或移除；输入已保留，请重新读取后添加。");
                        if(existing!=null){
                            bool sameText=OutstandingEditorText(existing.Html)==originalText,sameNote=SameProgressEditorContent(existing.NoteHtml,originalNoteHtml),sameImages=ProgressEditorImageKeys(existing.Html).SequenceEqual(ProgressEditorImageKeys(originalHtml),StringComparer.Ordinal),samePriority=existing.Priority==originalPriority;
                            if(deleting)CheckOutstandingDeletion(openedItem,existing);
                            if(textChanged && !sameText && OutstandingEditorText(existing.Html)!=OutstandingEditorText(OutstandingTextHtml(input.Text)))throw new Exception("这条事项的名称已在其他窗口修改。输入已保留，请重新读取后合并。");
                            // On manual retry only acknowledge the exact merged note
                            // that was sent for this unchanged editor version.
                            if(noteChanged && submittedNote!=null && submittedVersion==noteEditor.ChangeVersion &&
                                SameProgressEditorContent(existing.NoteHtml,submittedNote))noteChanged=false;
                            // Reject ambiguous edits before uploading any new pictures.
                            if(!deleting && noteChanged && !sameNote && uploadedNoteFiles.Count==0)
                                MergeOutstandingHtml(originalNoteHtml,noteEditor.Html,existing.NoteHtml);
                            if(priorityChanged && !samePriority && existing.Priority!=priority.SelectedIndex)throw new Exception("这条事项的优先级已在其他窗口修改。输入已保留，请重新读取后合并。");
                            if(removeExistingImages && !sameImages && ProgressEditorImageKeys(existing.Html).Count>0)throw new Exception("这条事项的图片已在其他窗口修改。输入已保留，请重新读取后合并。");
                        }
                        if(deleting)current.Items.Remove(existing);
                        else{
                            string latestHtml=existing==null?originalHtml:existing.Html??"";
                            string body=textChanged?OutstandingTextHtml(input.Text)+OutstandingImagesHtml(latestHtml):latestHtml;
                            if(removeExistingImages)body=OutstandingGalleryTag.Replace(body,"");
                            // Each editor may have kept the part (text or picture) the other removed.
                            if(pictures.Count==0 && !HasOutstandingNote(body))
                                throw new Exception("其他窗口已移除这条事项的文字或图片，合并后正文会为空。输入已保留，请补充文字或图片后再保存。");
                            string uploaded=await UploadOutstandingPictures(id,pictures,body);body+=uploaded;
                            string savedNote=existing==null?originalNoteHtml:existing.NoteHtml??"";
                            if(noteChanged) {
                                string proposedNote=await PersistOutstandingNoteEditorImages(id,noteEditor.Html,uploadedNoteFiles);
                                savedNote=MergeOutstandingHtml(originalNoteHtml,proposedNote,savedNote);
                            }
                            if(existing==null)current.Items.Add(new PendingItem{Id=draftId,Html=body,NoteHtml=savedNote,Priority=priority.SelectedIndex});else{existing.Html=body;existing.NoteHtml=savedNote;if(priorityChanged)existing.Priority=priority.SelectedIndex;}
                        }
                        // The saved list already contains the priority. The separate priority API
                        // is only needed for priority-only changes without a content write.
                        int version=noteEditor.ChangeVersion;
                        await WriteShared(id,current,delegate(List<PendingItem> rows){
                            if(deleting || !noteChanged)return;
                            var sent=rows.FirstOrDefault(row=>row.Id==(editingId??draftId));
                            submittedNote=sent==null?null:sent.NoteHtml;
                            submittedVersion=version;
                        });
                        persisted=true;uploadedNoteFiles.Clear();
                        // Commit editor baselines before optional image/view reads.
                        originalText=input.Text;originalNoteEditorHtml=noteEditor.Html;originalNoteVersion=noteEditor.ChangeVersion;noteDraftRestored=false;
                        originalPriority=priority.SelectedIndex;pictures.Clear();removeExistingImages=false;
                        if(deleting)RemoveLocalOutstandingAppearance(id,editingId);
                        else if(appearanceChanged)SetLocalOutstandingAppearance(id,editingId??draftId,SelectedAppearance(appearance));
                        originalAppearance=SelectedAppearance(appearance);
                        DeleteDraftCache("outstanding",id,savedDraftKey);
                        shared=current;
                        render();
                        var continueEditing=String.IsNullOrEmpty(continueEditingId)?null:shared.Items.FirstOrDefault(item=>item.Id==continueEditingId);
                        if(continueEditing!=null) {
                            loading=true;
                            list.SelectedItem=continueEditing;
                            loading=false;
                        }
                        await loadEditor(continueEditing,false,null);
                        feedback.Text=deleting?"遗留事项已删除，可按 Ctrl+Z 撤销。":"已正式保存。备注和图片随遗留事项保存，所有日期共享。";if(deleting)await RefreshUndo();return true;
                        }
                    }catch(Exception e){
                        if(persisted) {
                            Error(e,"遗留事项已保存，列表刷新未完成。点击查看详情。");
                            feedback.Text="遗留事项已保存，显示刷新未完成，可稍后重新打开查看。"+FloatingRefreshFailure(e);
                        } else if(UncertainOutstandingResponse(e)) {
                            Error(e,"遗留事项保存结果尚未确认，点击查看详情。");
                            feedback.Text="暂时无法确认保存结果，请先核对最新清单。"+FloatingSaveFailure(e);
                        } else {
                            Error(e);
                            feedback.Text=FloatingSaveFailure(e);
                        }
                        recover.Visible=!persisted && editingId!=null;
                        return persisted;
                    }
                    finally{writing=false;if(!dialog.IsDisposed)lockEntry(false);}
                };
                save.Click+=async delegate{await write(false);};remove.Click+=async delegate{if(editingId==null || MessageBox.Show(dialog,"确定删除当前遗留事项？删除后可按 Ctrl+Z 撤销。","删除遗留事项",MessageBoxButtons.YesNo,MessageBoxIcon.Warning)!=DialogResult.Yes)return;await write(true);};
                input.TextChanged+=delegate{if(!loading && !writing && dirty())feedback.Text="内容尚未保存；自动保存只缓存到 .cache，点击保存后才会正式提交。";};
                noteEditor.HtmlChanged+=delegate{if(!loading && !writing && noteDirty())feedback.Text="备注编辑仅缓存到 .cache；点击保存后才会正式提交。";};
                priority.SelectedIndexChanged+=delegate{if(!loading && !writing && dirty())feedback.Text="内容尚未保存；自动保存只缓存到 .cache，点击保存后才会正式提交。";};
                appearance.SelectedIndexChanged+=delegate{if(!loading && !writing && dirty())feedback.Text="背景色尚未保存；仅保存到本机，不会同步给协作成员。";};
                dialog.KeyDown+=delegate(object sender,KeyEventArgs e){
                    if(e.Control && e.KeyCode==Keys.V && !loading && !writing && !noteEditor.ContainsFocus) {
                        try{var bytes=FloatingClipboard.ImageOnlyBytes(Clipboard.GetDataObject());if(bytes!=null){e.SuppressKeyPress=true;pictures.Add(new PastedImage{Bytes=bytes});renderPreviews();feedback.Text="已粘贴遗留事项图片，可右击缩略图复制原图。";}}catch{feedback.Text="剪贴板读取失败，请重试。";}
                    }
                    if(e.Control && e.KeyCode==Keys.Enter){e.SuppressKeyPress=true;save.PerformClick();}
                };
                var autoTimer=new Timer{Interval=autoSaveSeconds*1000};autoTimer.Tick+=delegate{if(autoSaveEnabled && !loading && !writing && !noteEditor.IsPastePending && dirty())try{cacheOutstanding();}catch(Exception e){feedback.Text="草稿缓存失败："+e.Message+"；内容仍在当前窗口中。";}};autoTimer.Start();
                Action discardOutstandingChanges=delegate{
                    updateDiscarded=true;
                    autoTimer.Stop();
                    lastCached="";
                    DeleteDraftCache("outstanding",id,draftKey());
                };
                Exception verificationError=null;
                if(verify)dialog.Shown+=async delegate{
                    try{
                        if(!dialog.ShowInTaskbar)throw new Exception("Outstanding editor must have its own taskbar entry");
                        if(dialog.Modal || dialog.Owner!=null || !dialog.MinimizeBox || (owner!=null && !owner.Enabled))throw new Exception("Outstanding editor must keep other windows movable and minimizable");
                        string exactLines="\r\n第一行\r\n\r\n第二行\r\n";if(OutstandingEditorText(OutstandingTextHtml(exactLines))!=exactLines)throw new Exception("Outstanding editor changed user line breaks");
                        var unchangedItem=shared.Items.FirstOrDefault();
                        if(unchangedItem!=null){await edit(unchangedItem);await Task.Delay(120);if(dirty())throw new Exception("Opening an unchanged outstanding item was treated as an unsaved edit");noteEditor.Html="<p>格式&nbsp;保持</p>";originalNoteEditorHtml=noteEditor.Html;originalNoteVersion=noteEditor.ChangeVersion;noteEditor.Html="<P>格式\u00a0保持</P>";await Task.Delay(40);if(noteDirty())throw new Exception("Browser HTML normalization was treated as a user edit");if(!noteEditor.SimulateUserHtmlForTest("<p>真实修改</p>") || !noteDirty())throw new Exception("A real outstanding note edit was not detected");var otherItem=shared.Items.Skip(1).FirstOrDefault();if(otherItem!=null){await edit(otherItem);await Task.Delay(40);if(dirty())throw new Exception("Switching between unchanged outstanding items was treated as an unsaved edit");}await edit(null);if(dirty())throw new Exception("Opening an empty new outstanding item was treated as an unsaved edit");}
                        int count=shared.Items.Count;input.Text="编辑器图片验收";if(!noteEditor.SimulateUserHtmlForTest("<p>备注图片验收</p>"))throw new Exception("Outstanding note editor was not ready for input");priority.SelectedIndex=4;
                        using(var bitmap=new Bitmap(42,28))using(var stream=new MemoryStream()){using(var canvas=Graphics.FromImage(bitmap))canvas.Clear(Color.Teal);bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);pictures.Add(new PastedImage{Bytes=stream.ToArray()});}
                        using(var noteBitmap=new Bitmap(36,24))using(var noteStream=new MemoryStream()){using(var canvas=Graphics.FromImage(noteBitmap))canvas.Clear(Color.CornflowerBlue);noteBitmap.Save(noteStream,System.Drawing.Imaging.ImageFormat.Png);noteEditor.InsertImage(noteStream.ToArray());}
                        using(var noteBitmap=new Bitmap(30,22))using(var noteStream=new MemoryStream()){using(var canvas=Graphics.FromImage(noteBitmap))canvas.Clear(Color.Goldenrod);noteBitmap.Save(noteStream,System.Drawing.Imaging.ImageFormat.Png);noteEditor.InsertImage(noteStream.ToArray());}
                        if(noteEditor.ImageCount!=2)throw new Exception("Multiple note images were not retained in the editor");
                        if(!noteEditor.SimulateFirstImageDoubleClickForTest())throw new Exception("Outstanding note image did not expose double-click preview");await Task.Delay(80);if(noteImageDoubleClicks==0)throw new Exception("Outstanding note image double-click did not open the preview");
                        renderPreviews();await write(false);
                        if(shared.Items.Count!=count+1 || shared.Items.Last().Priority!=4 || Regex.Matches(shared.Items.Last().Html,@"<img\b").Count!=1 || !Plain(shared.Items.Last().NoteHtml).Contains("备注图片验收") || Regex.Matches(shared.Items.Last().NoteHtml,@"<img\b").Count!=2)throw new Exception("Outstanding editor note, image create or priority failed: "+feedback.Text);
                        loading=true;list.SelectedIndex=list.Items.Count-1;loading=false;await edit(shared.Items.Last());input.Text="编辑器修改验收";if(!noteEditor.SimulateUserHtmlForTest(noteEditor.Html.Replace("备注图片验收","备注修改验收")))throw new Exception("Outstanding note editor was not ready for update");priority.SelectedIndex=2;
                        using(var bitmap=new Bitmap(32,20))using(var stream=new MemoryStream()){bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);pictures.Add(new PastedImage{Bytes=stream.ToArray()});}
                        string editedItemId=editingId;await write(false);
                        if(editingId!=editedItemId || (list.SelectedItem as PendingItem)==null || ((PendingItem)list.SelectedItem).Id!=editedItemId)throw new Exception("Saving an existing outstanding item did not keep it open");
                        if(shared.Items.Count!=count+1 || shared.Items.Last().Priority!=2 || !shared.Items.Last().Html.Contains("编辑器修改验收") || Regex.Matches(shared.Items.Last().Html,@"<img\b").Count!=2)throw new Exception("Outstanding editor image or priority update failed: "+feedback.Text);
                        loading=true;list.SelectedIndex=list.Items.Count-1;loading=false;await edit(shared.Items.Last());
                        var editorImages=new List<GalleryImage>();CollectImages(editorImages,shared.Items.Last().Html,"遗留事项缩略图验收");
                        var noteImages=new List<GalleryImage>();CollectImages(noteImages,noteEditor.Html,"遗留事项备注多图验收");
                        // Note images render inline; only the item's own images appear in the thumbnail row.
                        if(editorImages.Count!=2 || noteImages.Count!=2 || previews.Controls.OfType<Panel>().Count()!=2 || !Plain(shared.Items.Last().NoteHtml).Contains("备注修改验收"))throw new Exception("Saved outstanding images or inline note images were lost");
                        await ShowImagePreview(editorImages[0],dialog,true);
                        input.Text+="未保存内容验收";cacheOutstanding();if(!HasDraftCache("outstanding",id,draftKey()))throw new Exception("Outstanding discard test could not create a draft cache");discardOutstandingChanges();if(dirty() || HasDraftCache("outstanding",id,draftKey()))throw new Exception("Discarding outstanding changes left dirty state or a draft cache");
                        using(var bitmap=new Bitmap(dialog.Width,dialog.Height)){dialog.DrawToBitmap(bitmap,new Rectangle(Point.Empty,dialog.Size));bitmap.Save(Path.Combine(data,"floating-outstanding-editor-test.png"));}
                    }catch(Exception e){verificationError=e;}finally{dialog.Close();}
                };
                bool closeAfterSave=false,closeSavePending=false;
                dialog.FormClosing+=async delegate(object sender,FormClosingEventArgs e){
                    if(closeAfterSave || editParentRequested || verify)return;
                    if(loading || writing || closeSavePending){e.Cancel=true;return;}
                    if(!dirty()){DeleteDraftCache("outstanding",id,draftKey());return;}
                    var choice=MessageBox.Show(dialog,"当前遗留事项尚未保存。是否保存后关闭？\r\n\r\n选择“不保存”会丢弃草稿，下次打开显示最近一次正式保存的内容。","遗留事项",MessageBoxButtons.YesNoCancel,MessageBoxIcon.Question);
                    if(choice==DialogResult.Cancel){e.Cancel=true;return;}
                    if(choice==DialogResult.No){discardOutstandingChanges();return;}
                    e.Cancel=true;closeSavePending=true;autoTimer.Stop();
                    // Start the save before yielding to the message loop. A
                    // queued shortcut or row selection must not start a second
                    // operation between confirmation and the first write.
                    bool saved=false;
                    try{saved=await write(false);}catch(Exception error){feedback.Text=error.Message;}
                    if(dialog.IsDisposed)return;
                    if(saved) {
                        closeAfterSave=true;
                        lockEntry(true);
                        // A synchronous save can finish inside FormClosing.
                        FloatingUi.Post(dialog,dialog.Close);
                        return;
                    }
                    closeSavePending=false;autoTimer.Start();
                    MessageBox.Show(dialog,feedback.Text+"\r\n\r\n窗口和输入已保留。","遗留事项保存未完成",MessageBoxButtons.OK,MessageBoxIcon.Warning);
                };
                using(var updateRegistration=RegisterUnsavedUpdateEditor("遗留事项编辑窗口",dirty,async delegate{return !writing && await write(false);},discardOutstandingChanges,()=>loading || writing || closeSavePending))
                try{editorEntry.Attach(dialog);await ShowEditorWindowAsync(dialog,owner);if(verificationError!=null)throw verificationError;}finally{autoTimer.Stop();autoTimer.Dispose();disposePreviews();}
            }
            editorEntry.Dispose();
            await LoadTasks();
        }catch(Exception e){if(verify)throw;Error(e);}finally{editorEntry.Dispose();}
        if(editParentRequested && !closing)await EditProgress(id,TaskTitle(id));
    }

    sealed class GalleryImage {public string Source,Caption;public byte[] Bytes;}
    string AttachmentPath(string source){return ImageAttachmentPath(source,url);}
    void CollectImages(List<GalleryImage> images,string html,string caption){CollectImages(images,html,caption,url);}
    async Task<List<GalleryImage>> GatherImages(long taskId,string onlyHtml,Form gallery,string scopeLabel=null){
        var images=new List<GalleryImage>();
        if(onlyHtml!=null){CollectImages(images,onlyHtml,TaskTitle(taskId)+" · "+(scopeLabel??"遗留事项"));return images;}
        var queue=new Queue<long>();var seen=new HashSet<long>();queue.Enqueue(taskId);
        while(queue.Count>0 && !gallery.IsDisposed){
            long id=queue.Dequeue();if(!seen.Add(id))continue;
            var task=await Api("GET","/tasks/"+id,null);string title=(string)task["title"];
            CollectImages(images,Convert.ToString(task["description"]),title+" · 描述");
            var history=await ReadHistory(id);var shared=ReadShared(history);int index=0;
            foreach(var item in shared.Items){index++;CollectImages(images,item.Html,title+" · 遗留事项 "+index);CollectImages(images,item.NoteHtml,title+" · 遗留事项 "+index+" · 备注");}
            foreach(var note in DailyHistory(history))CollectImages(images,ProgressDisplayBody((string)note["comment"]),title+" · "+DayOf(note)+" 进展");
            foreach(var note in history) {
                string html=(string)note["comment"];
                if(DayOf(note)=="" && ClassifyOutstandingComment(html)==OutstandingCommentKind.Other)CollectImages(images,html,title+" · 备注");
            }
            var relations=task["related_tasks"] as Dictionary<string,object>;if(relations!=null && relations.ContainsKey("subtask"))foreach(Dictionary<string,object> child in (IEnumerable)relations["subtask"])if(Convert.ToInt64(child["project_id"])==Convert.ToInt64(task["project_id"]))queue.Enqueue(Convert.ToInt64(child["id"]));
        }
        return images;
    }
    async Task<byte[]> DownloadImage(string path){
        string safe=AttachmentPath(path);if(safe==null)throw new Exception("不支持的图片地址。");
        // Request the attachment directly. Renew the session only if that request
        // is rejected, without a separate task read for each embedded image.
        bool renewed=false,retriedBusy=false;
        for(;;)using(var request=new HttpRequestMessage(HttpMethod.Get,url+safe)){
            string requestToken=token;
            request.Headers.Authorization=new System.Net.Http.Headers.AuthenticationHeaderValue("Bearer",requestToken);
            using(var response=await SendLocalRequest(http,request)){
                if(response.StatusCode==HttpStatusCode.Unauthorized && !renewed) {
                    renewed=true;await RefreshDesktopSession(requestToken);continue;
                }
                if(response.StatusCode==HttpStatusCode.ServiceUnavailable && !retriedBusy) {
                    retriedBusy=true;await Task.Delay(180,SaveCancellation);continue;
                }
                if(!response.IsSuccessStatusCode)throw new Exception("图片无法读取，请关闭窗口后重试。");
                return await response.Content.ReadAsByteArrayAsync();
            }
        }
    }
    async Task ShowSelectedImages(){
        if(busy || closing)return;long id=SelectedTaskId();if(id==0){status.Text="请先选中任务或遗留事项。";return;}
        var leaf=tasks.SelectedNode.Tag as OutstandingLeaf;await ShowImageGallery(id,leaf==null?null:OutstandingImageHtml(leaf),this);
    }
    async Task ShowImageGallery(long id,string onlyHtml,Form owner,string scopeLabel=null){
        var gallery=DpiDialog(new Form{Text="查看图片 · "+TaskTitle(id),Size=new Size(800,650),MinimumSize=new Size(400,300),Font=Font,TopMost=TopMost,StartPosition=FormStartPosition.CenterParent,ShowInTaskbar=false});
        var heading=new Label{Dock=DockStyle.Top,Height=42,Padding=new Padding(12,10,12,0),Text="正在收集图片…"};
        var flow=new FlowLayoutPanel{Dock=DockStyle.Fill,AutoScroll=true,FlowDirection=FlowDirection.TopDown,WrapContents=false,Padding=new Padding(10)};
        gallery.Controls.Add(flow);gallery.Controls.Add(heading);var bitmaps=new List<Image>();
        gallery.FormClosed+=delegate{foreach(var image in bitmaps)image.Dispose();};
        gallery.Show(owner);
        try{
            var images=await GatherImages(id,onlyHtml,gallery,scopeLabel);if(gallery.IsDisposed)return;
            heading.Text=images.Count==0?"没有图片。可在遗留事项、任务描述或每日进展中添加。":images.Count+" 张图片 · "+(onlyHtml==null?"当前任务及所有下级任务":(scopeLabel??"当前遗留事项"));
            int loaded=0;
            foreach(var item in images){
                if(gallery.IsDisposed)return;
                var card=new Panel{Width=Math.Max(340,flow.ClientSize.Width-38),Height=330,Margin=new Padding(0,0,0,18)};
                var label=new Label{Text=(++loaded)+". "+item.Caption,Dock=DockStyle.Top,Height=34,AutoEllipsis=true};
                var box=new ClipboardPictureBox{Dock=DockStyle.Fill,SizeMode=PictureBoxSizeMode.Zoom,BackColor=Color.White};card.Controls.Add(box);card.Controls.Add(label);flow.Controls.Add(card);
                new FloatingImageCopy(box,async delegate{return item.Bytes??await DownloadImage(item.Source);},delegate(string message){heading.Text=message;});
                box.DoubleClick+=async delegate{try{await ShowImagePreview(item,gallery);}catch(Exception error){heading.Text="图片预览失败："+error.Message;}};
                try{
                    byte[] bytes=item.Bytes??await DownloadImage(item.Source);if(gallery.IsDisposed)return;
                    using(var stream=new MemoryStream(bytes))using(var image=Image.FromStream(stream)){
                        double scale=Math.Min(1.0,Math.Min(800.0/image.Width,526.0/image.Height));var preview=new Bitmap(image,new Size(Math.Max(1,(int)(image.Width*scale)),Math.Max(1,(int)(image.Height*scale))));bitmaps.Add(preview);box.Image=preview;
                        card.Height=Math.Max(170,Math.Min(560,(int)((card.Width-10)*(double)image.Height/image.Width)+34));
                    }
                }catch{if(!gallery.IsDisposed)label.Text=item.Caption+" · 图片加载失败，关闭后重试。";}
            }
            if(!gallery.IsDisposed)flow.SizeChanged+=delegate{foreach(Control card in flow.Controls)card.Width=Math.Max(300,flow.ClientSize.Width-38);};
            if(selfTest && !gallery.IsDisposed){using(var bitmap=new Bitmap(gallery.Width,gallery.Height)){gallery.DrawToBitmap(bitmap,new Rectangle(Point.Empty,gallery.Size));bitmap.Save(Path.Combine(data,"floating-gallery-test.png"));}if(images.Count>0 && bitmaps.Count!=images.Count)throw new Exception("Gallery did not load every image");gallery.Close();}
        }catch(Exception e){if(selfTest){gallery.Close();throw;}if(!gallery.IsDisposed)heading.Text="图片读取失败："+e.Message;}
    }

    async Task TestInlinePriorityEdit(long targetId,long otherId,int priority,bool useSimpleMode) {
        var otherBefore=await Api("GET","/tasks/"+otherId,null);
        if(useSimpleMode){SetSimpleMode(true);await RefreshSimpleOutstanding();}
        var target=tasks.Nodes.Find(targetId.ToString(),true).First();
        tasks.SelectedNode=tasks.Nodes.Find(otherId.ToString(),true).First();target.EnsureVisible();
        SendSimpleMessage(tasks.Handle,0x114,new IntPtr(1),IntPtr.Zero);SendSimpleMessage(tasks.Handle,0x114,new IntPtr(1),IntPtr.Zero);tasks.Refresh();Point viewport=tasks.NativeScrollPosition();
        bool saved=false;Form opened=null;
        using(var driver=new Timer{Interval=25}) {
            driver.Tick+=delegate {
                opened=Application.OpenForms.Cast<Form>().FirstOrDefault(form=>form.Text=="优先级 · "+TaskTitle(targetId));
                if(opened==null || saved)return;
                var layout=opened.Controls.OfType<TableLayoutPanel>().Single();
                layout.Controls.OfType<ComboBox>().Single().SelectedIndex=priority;
                saved=true;driver.Stop();layout.Controls.OfType<Button>().Single(button=>button.Text=="保存优先级").PerformClick();
            };
            driver.Start();
            var link=tasks.PriorityLinkBounds(target);
            if(link.IsEmpty)throw new Exception("Visible task has no priority link");
            int coordinates=(link.Top+link.Height/2)<<16 | (link.Left+link.Width/2)&0xffff;
            SendSimpleMessage(tasks.Handle,0x201,new IntPtr(1),new IntPtr(coordinates));
            SendSimpleMessage(tasks.Handle,0x202,IntPtr.Zero,new IntPtr(coordinates));
            for(int attempt=0;attempt<400 && (!saved || busy || (opened!=null && !opened.IsDisposed));attempt++)await Task.Delay(25);
            if(!saved || busy || (opened!=null && !opened.IsDisposed))throw new Exception("Inline priority editor failed to save and close");
        }
        var updated=await Api("GET","/tasks/"+targetId,null);
        var otherAfter=await Api("GET","/tasks/"+otherId,null);
        if(PriorityNumber(updated)!=priority || PriorityNumber(otherBefore)!=PriorityNumber(otherAfter))throw new Exception("Priority click edited the wrong task or was not persisted");
        if(!tasks.Nodes.Find(targetId.ToString(),true).First().Text.Contains("[P"+priority+"]"))throw new Exception("Saved priority did not refresh its task label");
        if(tasks.NativeScrollPosition()!=viewport)throw new Exception("Priority edit changed the task tree scroll position");
        if(useSimpleMode)SetSimpleMode(false);
    }
    static async Task TestOutstandingMoveConfirmation(){
        var attempts=new List<bool>();
        int prompts=0;
        var challenge=new FloatingApiException(409,"POST","/tasks/4/outstanding/move","即将共享备注和图片",code:4101);
        Func<bool,Task> send=delegate(bool confirmed){
            attempts.Add(confirmed);if(!confirmed)throw challenge;
            return Task.FromResult(true);
        };
        Func<string,bool> approve=delegate(string prompt){
            prompts++;
            if(!prompt.Contains(challenge.Message) || !prompt.Contains("目标 B"))throw new Exception("Move prompt omitted target or server warning");
            return true;
        };
        if(await SubmitOutstandingMove("目标 B",send,prompt=>false) || !attempts.SequenceEqual(new[]{false}))throw new Exception("Declined item move was submitted");
        attempts.Clear();
        if(!await SubmitOutstandingMove("目标 B",send,approve) || prompts!=1 || !attempts.SequenceEqual(new[]{false,true}))throw new Exception("Item move did not retry exactly once after consent");
        attempts.Clear();
        if(!await SubmitOutstandingMove("目标 B",flag=>{attempts.Add(flag);return Task.FromResult(true);},approve) || prompts!=1 || !attempts.SequenceEqual(new[]{false}))throw new Exception("Consent carried over into a new item move");
        foreach(var failure in new[]{challenge,new FloatingApiException(409,"POST",challenge.Path,"位置改变",code:4092),new FloatingApiException(403,"POST",challenge.Path,"只读",code:4101),new FloatingApiException(409,"POST","/oauth/token","续期失败",true,4101)}){
            attempts.Clear();prompts=0;
            try {
                await SubmitOutstandingMove("目标 B",flag=>{attempts.Add(flag);throw failure;},approve);
                throw new Exception("Rejected item move reported success");
            }catch(FloatingApiException e){
                bool retry=failure==challenge;
                if(e!=failure || prompts!=(retry?1:0) || !attempts.SequenceEqual(retry?new[]{false,true}:new[]{false}))throw new Exception("Unexpected consent prompt or retry");
            }
        }
    }
    async Task TestInteractions(){
        await TestOutstandingMoveConfirmation();
        var project=projects.SelectedItem as Project;var created=new List<long>();bool originalShowCompleted=showCompleted.Checked;
        {
            if(!SameProgressEditorContent("<P>备注</P><IMG src=\"data:image/png;base64,AA==\" data-tasktrace-src=\"/api/v1/tasks/1/attachments/2\">","<p>备注</p><img data-tasktrace-src='/api/v1/tasks/1/attachments/2' src='data:image/png;base64,changed'>") || SameProgressEditorContent("<p>备注</p>","<p>已修改</p>"))throw new Exception("Progress editor unchanged-content comparison failed");
            for(int number=0;number<=9;number++)if(PriorityNumber(new Dictionary<string,object>{{"priority",10-number}})!=number)throw new Exception("Priority range mapping failed");
            if(PriorityNumber(new Dictionary<string,object>{{"priority",0}})!=9)throw new Exception("Default priority is not nine");
            var ids=new List<long>();foreach(string title in new[]{"拖动验收 A","拖动验收 B","拖动验收 C"}){var item=await Api("POST","/projects/"+project.Id+"/tasks",new{title=title});long value=Convert.ToInt64(item["id"]);ids.Add(value);created.Add(value);}
            long a=ids[0],b=ids[1],c=ids[2];long child=await CreateSubtask(a,project.Id,"可拖动子任务"),sibling=await CreateSubtask(b,project.Id,"另一个子任务");created.Add(child);created.Add(sibling);
            await LoadTasks();
            foreach(long rootId in ids)await Api("POST","/tasks/"+rootId+"/move",new{parent_id=0,before_task_id=0,project_view_id=taskViewId});await LoadTasks();
            Func<long,TreeNode> node=delegate(long id){return tasks.Nodes.Find(id.ToString(),true).First();};
            if(!node(child).Text.StartsWith("1.1. "))throw new Exception("Nested task numbering failed");
            var childMove=MakeDropPlan(node(child),node(b),0);if(childMove==null || childMove.ParentId!=b)throw new Exception("Child drop target was not resolved");await ExecuteDrop(childMove);
            if(node(child).Parent!=node(b) || ParentOf(child)!=b)throw new Exception("Task reparent did not survive reload");
            if(MakeDropPlan(node(b),node(child),0)!=null)throw new Exception("Cycle drop was allowed");
            var reorder=MakeDropPlan(node(c),node(a),-1);if(reorder==null || reorder.BeforeId!=a)throw new Exception("Sibling drop position failed");await ExecuteDrop(reorder);
            if((long)tasks.Nodes[0].Tag!=c || !tasks.Nodes[0].Text.StartsWith("1. "))throw new Exception("Root ordering did not survive reload");
            await ExecuteDrop(MakeDropPlan(node(child),node(sibling),-1));
            if((long)node(b).Nodes[0].Tag!=child || !node(child).Text.StartsWith("3.1. "))throw new Exception("Child manual ordering failed");
            await Api("PATCH","/tasks/"+a,new{priority=2});await Api("PATCH","/tasks/"+b,new{priority=10});rendering=true;prioritySort.Checked=true;rendering=false;await LoadTasks();
            if((long)tasks.Nodes[0].Tag!=b || (long)tasks.Nodes[1].Tag!=a || (long)tasks.Nodes[2].Tag!=c || !node(b).Text.Contains("[P0]"))throw new Exception("Lower displayed priority did not sort first");
            if(node(child).Parent!=node(b))throw new Exception("Priority sorting detached children");
            var preference=ReadObject(File.ReadAllText(Path.Combine(data,"floating-order.json")));if(!Convert.ToBoolean(preference["priority"]))throw new Exception("Sort preference not persisted");
            await Api("PATCH","/tasks/"+child,new{title="可拖动子任务 "+new string('长',120)});await LoadTasks();
            await TestInlinePriorityEdit(child,b,3,false);await TestInlinePriorityEdit(child,b,9,true);
            await ExecuteDrop(MakeDropPlan(node(c),node(a),-1));if(prioritySort.Checked)throw new Exception("Manual drag did not restore manual ordering");
            SetSimpleMode(true);await LoadTasks();
            var compactMove=MakeDropPlan(node(child),node(a),0);if(compactMove==null || compactMove.ParentId!=a)throw new Exception("Compact task drop target was not resolved");await ExecuteDrop(compactMove);
            if(node(child).Parent!=node(a) || MakeDropPlan(node(a),node(child),0)!=null)throw new Exception("Compact task reparent or cycle protection failed");
            compactMove=MakeDropPlan(node(child),node(sibling),-1);if(compactMove==null || compactMove.ParentId!=b || compactMove.BeforeId!=sibling)throw new Exception("Compact sibling drop target was not resolved");await ExecuteDrop(compactMove);
            if(node(child).Parent!=node(b) || node(b).Nodes[0]!=node(child))throw new Exception("Compact child ordering did not survive reload");
            SetSimpleMode(false);
            rendering=true;showCompleted.Checked=true;rendering=false;await LoadTasks();
            var pictures=new List<PastedImage>();using(var bitmap=new Bitmap(80,50)){using(var canvas=Graphics.FromImage(bitmap))canvas.Clear(Color.SteelBlue);using(var stream=new MemoryStream()){bitmap.Save(stream,System.Drawing.Imaging.ImageFormat.Png);pictures.Add(new PastedImage{Bytes=stream.ToArray()});}}
            string imageHtml=await UploadOutstandingPictures(a,pictures);var source=new SharedList();source.Items.Add(new PendingItem{Id="drag-image",Html="带图片的遗留事项"+imageHtml,Done=true,Priority=3});source.Items.Add(new PendingItem{Id="drag-text",Html="其他事项"});
            var target=new SharedList();target.Items.Add(new PendingItem{Id="existing",Html="已存在的遗留事项"});
            Func<long,string,TreeNode> leaf=delegate(long id,string itemId){return node(id).Nodes.Cast<TreeNode>().Single(item=>item.Tag is OutstandingLeaf && ((OutstandingLeaf)item.Tag).Id==itemId);};
            await WriteShared(a,source);
            await WriteShared(b,target);
            SharedList moved=null;
            foreach(bool compact in new[]{false,true}) {
                SetSimpleMode(compact);
                if(compact)await Api("POST","/tasks/"+b+"/outstanding/move",new {item_id="drag-image",target_task_id=a,before_item_id="drag-text"});
                await LoadTasks();
                var sourceLeaf=leaf(a,"drag-image");tasks.SelectedNode=sourceLeaf;
                if(SelectedTaskId()!=a || MakeDropPlan(node(a),leaf(b,"existing"),0)!=null || MakeDropPlan(sourceLeaf,sourceLeaf,0)!=null)throw new Exception("Direct outstanding owner or invalid drop protection failed");
                var append=MakeDropPlan(sourceLeaf,node(b),0);
                if(append==null || append.TaskId!=a || append.TargetId!=b || append.ItemId!="drag-image" || append.BeforeItemId!="")throw new Exception("Direct outstanding task append target was not resolved");
                await ExecuteDrop(append);
                moved=ReadShared(await ReadHistory(b));var remaining=ReadShared(await ReadHistory(a));
                if(moved.Items.Count!=2 || moved.Items[0].Id!="existing" || moved.Items[1].Id!="drag-image" || !moved.Items[1].Done || moved.Items[1].Priority!=3 || remaining.Items.Count!=1 || remaining.Items[0].Id!="drag-text")throw new Exception("Outstanding move lost contents, completion, priority or append order");
                if(moved.Items[1].Html.Contains("/tasks/"+a+"/attachments/"))throw new Exception("Moved image still depends on source task");
                if(leaf(b,"drag-image").Parent!=node(b) || !node(b).IsExpanded)throw new Exception("Moved outstanding item was not directly visible under its task");
                var before=MakeDropPlan(leaf(b,"drag-image"),leaf(b,"existing"),-1);
                if(before==null || before.TargetId!=b || before.BeforeItemId!="existing")throw new Exception("Direct outstanding before target was not resolved");
                await ExecuteDrop(before);moved=ReadShared(await ReadHistory(b));if(moved.Items[0].Id!="drag-image")throw new Exception("Outstanding before reorder not saved");
                var after=MakeDropPlan(leaf(b,"drag-image"),leaf(b,"existing"),1);
                if(after==null || after.TargetId!=b || after.BeforeItemId!="")throw new Exception("Direct outstanding after target was not resolved");
                await ExecuteDrop(after);moved=ReadShared(await ReadHistory(b));if(moved.Items[0].Id!="existing" || moved.Items[1].Id!="drag-image")throw new Exception("Outstanding after reorder not saved");
                if(tasks.SelectedNode!=leaf(b,"drag-image"))throw new Exception("Moved item selection changed to the parent task");
                rendering=true;singleLine.Checked=true;rendering=false;ApplyTaskTreeLayout();await LoadTasks();
                var text=FindRefreshNode("leaf:"+a+":drag-text");
                var first=FindRefreshNode("leaf:"+b+":existing");
                var second=FindRefreshNode("leaf:"+b+":drag-image");
                if(text==null || first==null || second==null || first.Parent!=null)throw new Exception("Flat move fixture missing");
                foreach(int zone in new[]{-1,0,1}){
                    var plan=MakeDropPlan(text,first,zone);
                    if(plan==null || plan.TargetId!=b || plan.BeforeItemId!=(zone<0?"existing":"drag-image"))throw new Exception("Incorrect flat item anchor");
                }
                if(MakeDropPlan(text,second,1).BeforeItemId!="" || MakeDropPlan(second,first,1).BeforeItemId!="")throw new Exception("Flat move mixed tasks or used the source as its own anchor");
                rendering=true;singleLine.Checked=false;rendering=false;ApplyTaskTreeLayout();
            }
            SetSimpleMode(false);
            await Api("DELETE","/tasks/"+a,null);created.Remove(a);await LoadTasks();
            var images=new List<GalleryImage>();CollectImages(images,moved.Items[1].Html,"test");if(images.Count!=1)throw new Exception("Gallery did not discover moved image");
            byte[] bytes=await DownloadImage(images[0].Source);using(var stream=new MemoryStream(bytes))using(var bitmap=Image.FromStream(stream))if(bitmap.Width!=80)throw new Exception("Image copy was corrupted after source deletion");
            if(AttachmentPath("https://example.com/api/v1/tasks/1/attachments/1")!=null || AttachmentPath("//example.com/api/v1/tasks/1/attachments/1")!=null)throw new Exception("External gallery URL was accepted");
            foreach(bool compact in new[]{false,true}) {
                SetSimpleMode(compact);await LoadTasks();
                var pictureLeaf=leaf(b,"drag-image");node(b).Expand();pictureLeaf.EnsureVisible();tasks.SelectedNode=pictureLeaf;
                if(SelectedTaskId()!=b || tasks.SimpleImageBounds(pictureLeaf).IsEmpty)throw new Exception("Direct outstanding image link or owner is unavailable in this layout");
                await ShowSelectedImages();await ShowImageGallery(b,null,this);
                await EditOutstanding(b,false,true);
            }
            SetSimpleMode(false);
            foreach(var item in moved.Items)if(String.IsNullOrEmpty(OutstandingText(item.Html)))throw new Exception("Image-only outstanding title missing");
            tasks.Nodes[0].Expand();using(var bitmap=new Bitmap(Width,Height)){DrawToBitmap(bitmap,new Rectangle(Point.Empty,Size));bitmap.Save(Path.Combine(data,"floating-interactions-test.png"));}
            File.WriteAllText(Path.Combine(data,"floating-interactions-test.txt"),"PASS: drop targets, task parent/order persisted, cycle blocked, hierarchical numbering, task and outstanding priorities 0-9 + default 9, persisted sort setting, inline priority links in full/simple mode, manual drag restores manual order, shared full/simple task and direct outstanding drop targets, before/after reorder + cross-task append preserving outstanding completion and priority, copied image survives deleting source, image links + scoped/task galleries + image editor in both layouts, external URLs rejected.");
        }
        {
            foreach(long id in created.AsEnumerable().Reverse())try{await Api("DELETE","/tasks/"+id,null);}catch{}
            rendering=true;prioritySort.Checked=false;showCompleted.Checked=originalShowCompleted;rendering=false;await LoadTasks();
        }
    }
}

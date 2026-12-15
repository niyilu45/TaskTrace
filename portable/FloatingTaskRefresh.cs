// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Collections;
using System.Collections.Generic;
using System.Drawing;
using System.Linq;
using System.Threading;
using System.Threading.Tasks;
using System.Windows.Forms;

internal sealed partial class FloatingWindow {
    int taskLoadVersion;

    string TaskViewContext(bool includeQuery=true) {
        var selected=projects.SelectedItem as Project;
        return json.Serialize(new object[]{selected==null?0:selected.Id,includeQuery?search.Text:"",includeQuery?page:1,SelectedDisplayStatuses(),singleLine.Checked,ShowTaskRows,ShowOutstandingRows,
            prioritySort.Checked,completionSort.ToArray(),showCompletion.Checked,visiblePriorities.OrderBy(value=>value).ToArray(),grayCompleted,strikeCompleted,completedHideDelayMinutes});
    }
    static string OutstandingCompletionKey(long taskId,string itemId) {return taskId+":"+itemId;}
    void RememberTaskCompletion(long id,bool done) {
        if(done && completedHideDelayMinutes>0) {
            recentlyCompletedTasks[id]=DateTime.UtcNow;
            Dictionary<string,object> previous;string state=taskCache.TryGetValue(id,out previous)?TaskStatusValue(previous):"to-do";
            recentlyCompletedTaskStates[id]=state=="done"?"to-do":state;
        } else {recentlyCompletedTasks.Remove(id);recentlyCompletedTaskStates.Remove(id);}
    }
    void RememberOutstandingCompletion(long taskId,string itemId,bool done) {
        string key=OutstandingCompletionKey(taskId,itemId);
        if(done && completedHideDelayMinutes>0)recentlyCompletedOutstanding[key]=DateTime.UtcNow;
        else recentlyCompletedOutstanding.Remove(key);
    }
    void PruneRecentCompletions(DateTime now) {
        var cutoff=now.AddMinutes(-completedHideDelayMinutes);
        foreach(var pair in recentlyCompletedTasks.Where(pair=>pair.Value<=cutoff).ToArray()) {
            recentlyCompletedTasks.Remove(pair.Key);
            recentlyCompletedTaskStates.Remove(pair.Key);
        }
        foreach(var pair in recentlyCompletedOutstanding.Where(pair=>pair.Value<=cutoff).ToArray())
            recentlyCompletedOutstanding.Remove(pair.Key);
    }
    bool KeepRecentlyCompleted(DateTime completed,ref DateTime nextRefreshUtc) {
        if(completedHideDelayMinutes<=0)return false;
        DateTime deadline=completed.AddMinutes(completedHideDelayMinutes);
        if(deadline<=DateTime.UtcNow)return false;
        if(deadline<nextRefreshUtc)nextRefreshUtc=deadline;
        return true;
    }
    bool HideCompletedTask(long id,bool done,ref DateTime nextRefreshUtc) {
        if(!done){recentlyCompletedTasks.Remove(id);recentlyCompletedTaskStates.Remove(id);return false;}
        if(showCompleted.Checked)return false;
        DateTime completed;
        string previous;recentlyCompletedTaskStates.TryGetValue(id,out previous);
        if(MatchesDisplayState(previous??"to-do") && recentlyCompletedTasks.TryGetValue(id,out completed) && KeepRecentlyCompleted(completed,ref nextRefreshUtc))return false;
        recentlyCompletedTasks.Remove(id);recentlyCompletedTaskStates.Remove(id);return true;
    }
    bool HideCompletedOutstanding(long taskId,PendingItem item,ref DateTime nextRefreshUtc) {
        string key=OutstandingCompletionKey(taskId,item.Id);
        if(!item.Done){recentlyCompletedOutstanding.Remove(key);return !MatchesDisplayState("to-do");}
        if(showCompleted.Checked)return false;
        DateTime completed;
        if(MatchesDisplayState("to-do") && recentlyCompletedOutstanding.TryGetValue(key,out completed) && KeepRecentlyCompleted(completed,ref nextRefreshUtc))return false;
        recentlyCompletedOutstanding.Remove(key);return true;
    }
    SharedList FilterCompletedOutstanding(long taskId,SharedList source,ref DateTime nextRefreshUtc) {
        if(source==null)return null;
        var filtered=new SharedList {CommentId=source.CommentId};
        foreach(var item in source.Items)if(!HideCompletedOutstanding(taskId,item,ref nextRefreshUtc))filtered.Items.Add(item);
        return filtered;
    }
    bool TaskLoadCurrent(int version,string context,bool background) {
        return version==taskLoadVersion && !closing && !IsDisposed && context==TaskViewContext() &&
            (!background || (Visible && !collapsed && !busy && !rendering && !dragging && !AutoRefreshInteractionActive()));
    }
    async Task<List<Project>> FetchProjects() {
        var result=new List<Project>();
        for(int p=1;;p++) {
            var list=await Api("GET","/projects?per_page=100&page="+p,null);
            int count=0;
            foreach(Dictionary<string,object> item in (IEnumerable)list["items"]) {
                result.Add(new Project{Id=Convert.ToInt64(item["id"]),Title=(string)item["title"]});count++;
            }
            if(count==0 || result.Count>=Convert.ToInt32(list["total"]))return result;
        }
    }
    static string RefreshNodeKey(TreeNode node) {
        if(node==null)return "";
        if(node.Tag is long)return "task:"+node.Tag;
        var leaf=node.Tag as OutstandingLeaf;
        if(leaf!=null)return "leaf:"+leaf.TaskId+":"+leaf.Id;
        return "";
    }
    TreeNode FindRefreshNode(string key) {
        if(key=="")return null;
        var pending=new Queue<TreeNode>(tasks.Nodes.Cast<TreeNode>());
        while(pending.Count>0) {
            var node=pending.Dequeue();if(RefreshNodeKey(node)==key)return node;
            foreach(TreeNode child in node.Nodes)pending.Enqueue(child);
        }
        return null;
    }
    bool SameTaskTree(IEnumerable<TreeNode> previous,IEnumerable<TreeNode> current) {
        using(var left=previous.GetEnumerator())
        using(var right=current.GetEnumerator()) {
            while(left.MoveNext()) {
                if(!singleLine.Checked && !(left.Current.Tag is long))continue;
                if(!right.MoveNext() || !SameTaskTreeNode(left.Current,right.Current))return false;
            }
            return !right.MoveNext();
        }
    }

    bool SameTaskTreeNode(TreeNode previous,TreeNode current) {
        if(previous.Text!=current.Text || previous.Checked!=current.Checked)return false;
        var left=previous.Tag as OutstandingLeaf;
        var right=current.Tag as OutstandingLeaf;
        if(left!=null && right!=null)
            return left.TaskId==right.TaskId && left.Id==right.Id && left.Done==right.Done &&
                left.Priority==right.Priority && left.Completion==right.Completion && left.Html==right.Html &&
                left.NoteHtml==right.NoteHtml && left.CompletedAt==right.CompletedAt && left.ReminderAt==right.ReminderAt &&
                left.RepeatRule==right.RepeatRule && left.EffectiveColorKey==right.EffectiveColorKey;

        var leftTask=previous as TaskNode;
        var rightTask=current as TaskNode;
        return previous.Tag is long && Object.Equals(previous.Tag,current.Tag) &&
            previous.ToolTipText==current.ToolTipText &&
            (leftTask==null?null:leftTask.EffectiveColorKey)==(rightTask==null?null:rightTask.EffectiveColorKey) &&
            (leftTask==null?0:leftTask.ReminderCount)==(rightTask==null?0:rightTask.ReminderCount) &&
            SameTaskTree(previous.Nodes.Cast<TreeNode>(),current.Nodes.Cast<TreeNode>());
    }
    static void CollectFlatTaskNodes(TreeNode node,List<TreeNode> flat) {
        var children=node.Nodes.Cast<TreeNode>().Where(child=>child.Tag is long).ToList();
        flat.Add(node);foreach(var child in children)CollectFlatTaskNodes(child,flat);
    }
    static int TaskNodePriority(TreeNode node,Dictionary<long,Dictionary<string,object>> all) {return node!=null&&node.Tag is long&&all.ContainsKey((long)node.Tag)?PriorityNumber(all[(long)node.Tag]):9;}
    static void SortTaskHierarchy(List<TreeNode> roots,Dictionary<long,Dictionary<string,object>> all,bool byPriority=true) {
        var sorted=roots.Select((node,index)=>new{node,index}).OrderBy(value=>value.node.Checked).ThenBy(value=>byPriority?TaskNodePriority(value.node,all):0).ThenBy(value=>value.index).Select(value=>value.node).ToArray();roots.Clear();roots.AddRange(sorted);
        foreach(var node in roots){var children=node.Nodes.Cast<TreeNode>().Where(child=>child.Tag is long).ToList();SortTaskHierarchy(children,all,byPriority);node.Nodes.Clear();node.Nodes.AddRange(children.ToArray());}
    }
    List<TreeNode> PrepareSingleLineNodes(List<TreeNode> nodes,Dictionary<long,Dictionary<string,object>> all) {
        var ordered=OrderCompletionNodes(nodes,all);
        RenumberSingleLineNodes(ordered);return ordered;
    }
    List<TreeNode> FlattenTaskNodes(List<TreeNode> roots,Dictionary<long,Dictionary<string,object>> all,Dictionary<long,long> parents,Dictionary<long,SharedList> sharedLists,HashSet<long> matchingTasks=null,long selectedTaskRow=0) {
        var flat=new List<TreeNode>();foreach(var root in roots)CollectFlatTaskNodes(root,flat);
        // Determine depth from the whole task hierarchy, including children hidden by filters.
        var parentIds=new HashSet<long>(parents.Values);
        foreach(var node in flat)if(node.Parent!=null)node.Remove();
        var visible=new List<TreeNode>();
        foreach(var node in flat) {
            long id=(long)node.Tag;SharedList shared;sharedLists.TryGetValue(id,out shared);
            // Pin a selected parent across layouts, but never bypass the active filters.
            if(ShowTaskRows && (id==selectedTaskRow || !parentIds.Contains(id)) &&
                (matchingTasks==null || matchingTasks.Contains(id)))visible.Add(node);
            if(!ShowOutstandingRows || shared==null || shared.Items.Count==0)continue;
            var titles=new List<string>();long cursor=id;
            while(all.ContainsKey(cursor)) {titles.Add((string)all[cursor]["title"]);if(!parents.ContainsKey(cursor))break;cursor=parents[cursor];}
            string path=TaskTreeView.SingleLineSeparator+String.Join(TaskTreeView.SingleLineSeparator,titles);
            for(int index=0;index<shared.Items.Count;index++)visible.Add(CreateOutstandingNode(id,shared.Items[index],index,path,parents));
        }
        return visible;
    }
    static async Task<List<Dictionary<string,object>>> ReadOutstandingPages(long id,string query,Func<string,Task<Dictionary<string,object>>> read,Func<bool> current) {
        var notes=new List<Dictionary<string,object>>();
        for(int pageIndex=1;;pageIndex++) {
            if(current!=null && !current())return null;
            var result=await read("/tasks/"+id+"/comments?per_page=100&page="+pageIndex+"&order_by=desc"+query);
            if(current!=null && !current())return null;
            int count=0;foreach(Dictionary<string,object> note in (IEnumerable)result["items"]){notes.Add(note);count++;}
            if(count==0 || pageIndex>=Convert.ToInt32(result["total_pages"]))return notes;
        }
    }
    async Task<SharedList> ReadOutstandingList(long id,long commentCount,Func<string,Task<Dictionary<string,object>>> read,Func<bool> current) {
        if(current!=null && !current())return null;
        if(commentCount==0)return new SharedList();
        // Small/legacy tasks keep their one-page read. Large histories only need the current
        // shared list, never the daily progress, attachments or audit comments around it.
        if(commentCount>100) {
            var matching=await ReadOutstandingPages(id,"&q="+Uri.EscapeDataString(SharedHeading),read,current);
            if(matching==null)return null;
            if(matching.Any(note=>IsSharedComment(Convert.ToString(note["comment"]))))return ReadShared(matching);
        }
        var history=await ReadOutstandingPages(id,"",read,current);
        return history==null?null:ReadShared(history);
    }
    async Task ReadSharedLists(IEnumerable<long> ids,Dictionary<long,SharedList> destination,Dictionary<long,Dictionary<string,object>> all,Func<bool> current) {
        using(var gate=new SemaphoreSlim(4,4)) {
            await Task.WhenAll(ids.Distinct().Select(async delegate(long id){
                if(!current())return;
                await gate.WaitAsync();
                try {
                    if(!current())return;
                    object count;long commentCount=all[id].TryGetValue("comment_count",out count)&&count!=null?Convert.ToInt64(count):-1;
                    var shared=await ReadOutstandingList(id,commentCount,path=>Api("GET",path,null),current);
                    if(shared!=null && current())destination[id]=shared;
                }finally{gate.Release();}
            }));
        }
    }
    // Editors fetch task details separately. Keep just what the list and its filters
    // use, including parent IDs without the nested task descriptions and relations.
    static readonly string[] TaskListFields = {
        "id", "title", "done", "status", "priority", "percent_done", "index", "comment_count", "reminders",
    };
    static Dictionary<string,object> CacheTaskListItem(Dictionary<string,object> task) {
        var result=new Dictionary<string,object>(TaskListFields.Length+1);
        foreach(string field in TaskListFields) {
            object value;
            if(task.TryGetValue(field,out value))result.Add(field,value);
        }
        object rawRelations,rawParents;
        if(task.TryGetValue("related_tasks",out rawRelations)) {
            var relations=rawRelations as Dictionary<string,object>;
            if(relations!=null && relations.TryGetValue("parenttask",out rawParents) && rawParents!=null) {
                result["related_tasks"]=new Dictionary<string,object>{
                    {"parenttask",((IEnumerable)rawParents).Cast<Dictionary<string,object>>()
                        .Select(parent=>new Dictionary<string,object>{{"id",parent["id"]}}).ToArray()},
                };
            }
        }
        return result;
    }
    async Task<bool> LoadTasks(bool background=false,bool filterOnly=false,TreeNode revealSelection=null) {
        DateTime nextCompletionRefreshUtc=DateTime.MaxValue;
        PruneRecentCompletions(DateTime.UtcNow);
        int version=++taskLoadVersion;
        string context=TaskViewContext();
        Func<bool> current=delegate{return TaskLoadCurrent(version,context,background);};
        var oldProject=projects.SelectedItem as Project;
        long requestedProject=oldProject==null?preferredProjectId:oldProject.Id;
        filterOnly=filterOnly && filterDataReady && !projectsDirty && filterProjectId==requestedProject && filterSnapshotContext==TaskViewContext(false);
        var projectList=filterOnly?projects.Items.Cast<Project>().ToList():(projectsDirty || background)?await FetchProjects():projects.Items.Cast<Project>().ToList();
        if(!current())return false;
        var project=projectList.FirstOrDefault(item=>item.Id==requestedProject)??projectList.FirstOrDefault();
        var all=filterOnly?new Dictionary<long,Dictionary<string,object>>(taskCache):new Dictionary<long,Dictionary<string,object>>();
        var ordered=filterOnly?new List<long>(filterTaskIds):new List<long>();
        if(project!=null && !filterOnly)for(int fetchPage=1;;fetchPage++) {
            var result=await Api("GET","/projects/"+project.Id+"/tasks?per_page=100&page="+fetchPage+"&sort_by=id&order_by=desc&expand=comment_count&tasktrace_summary=true",null);
            if(!current())return false;
            int count=0;
            foreach(Dictionary<string,object> item in (IEnumerable)result["items"]) {
                long id=Convert.ToInt64(item["id"]);count++;
                if(!all.ContainsKey(id))ordered.Add(id);all[id]=CacheTaskListItem(item);
            }
            if(count==0 || fetchPage>=Convert.ToInt32(result["total_pages"]))break;
        }
        var order=filterOnly?filterOrder:project==null?new TaskOrderState():await FetchTaskOrder(project.Id,all);
        if(!TaskLoadCurrent(version,context,background))return false;
        Func<long,double> position=delegate(long id){double value;return order.Positions.TryGetValue(id,out value)&&value>0?value:Double.MaxValue;};
        ordered=ordered.OrderBy(position).ThenBy(id=>id).ToList();
        var parents=new Dictionary<long,long>();
        foreach(long id in ordered) {
            object relationsValue,parentValue;
            if(!all[id].TryGetValue("related_tasks",out relationsValue))continue;
            var relations=relationsValue as Dictionary<string,object>;
            if(relations==null || !relations.TryGetValue("parenttask",out parentValue) || parentValue==null)continue;
            foreach(Dictionary<string,object> parent in (IEnumerable)parentValue) {
                long parentId=Convert.ToInt64(parent["id"]);
                if(parentId!=id && all.ContainsKey(parentId) && (!parents.ContainsKey(id) || parentId<parents[id]))parents[id]=parentId;
            }
        }
        foreach(long id in ordered) {
            var seen=new HashSet<long>();long cursor=id;
            while(parents.ContainsKey(cursor)) {
                if(!seen.Add(cursor)){parents.Remove(cursor);break;}cursor=parents[cursor];
            }
        }
        var included=new HashSet<long>();var matches=new HashSet<long>();var matchingTasks=new HashSet<long>();string query=search.Text.Trim();
        // A task's own visibility must not decide whether we read its outstanding
        // list. Completed/nonmatching owners can still contain matching entries.
        var reminderSharedLists=filterOnly?new Dictionary<long,SharedList>(filterSharedLists):new Dictionary<long,SharedList>();
        if(!filterOnly && visiblePriorities.Count>0 && (ShowTaskRows || ShowOutstandingRows))
            await ReadSharedLists(ordered,reminderSharedLists,all,current);
        if(!current())return false;
        var selection=revealSelection??tasks.SelectedNode;
        string selectedKey=RefreshNodeKey(selection),topKey=RefreshNodeKey(tasks.TopNode);
        long selectedTaskRow=selection!=null && selection.Tag is long && (revealSelection!=null || taskSurface.IsSelected(selection))?(long)selection.Tag:0;
        var sharedLists=new Dictionary<long,SharedList>();
        var parentIds=new HashSet<long>(parents.Values);int searchableCount=0,searchMatches=0;
        foreach(long id in ordered) {
            bool titleMatch=query.Length==0 || Convert.ToString(all[id]["title"]).IndexOf(query,StringComparison.OrdinalIgnoreCase)>=0;
            bool doneMatch=Convert.ToBoolean(all[id]["done"]);
            bool taskEligible=ShowTaskRows && !HideCompletedTask(id,doneMatch,ref nextCompletionRefreshUtc) && (doneMatch || MatchesDisplayState(TaskStatusValue(all[id]))) && MatchesPriority(all[id]);
            bool taskMatch=taskEligible && titleMatch;
            if(taskEligible && (!singleLine.Checked || !parentIds.Contains(id) || id==selectedTaskRow)){searchableCount++;if(titleMatch)searchMatches++;}
            if(taskMatch)matchingTasks.Add(id);
            SharedList saved;
            if(!reminderSharedLists.TryGetValue(id,out saved))saved=new SharedList();
            var filtered=new SharedList{CommentId=saved.CommentId};
            if(ShowOutstandingRows)foreach(var item in saved.Items) {
                if(HideCompletedOutstanding(id,item,ref nextCompletionRefreshUtc) || !MatchesPriority(item))continue;
                searchableCount++;
                if(!titleMatch && OutstandingText(item.Html,item.NoteHtml,url).IndexOf(query,StringComparison.OrdinalIgnoreCase)<0)continue;
                searchMatches++;filtered.Items.Add(item);
            }
            sharedLists[id]=filtered;
            if(!taskMatch && filtered.Items.Count==0)continue;
            matches.Add(id);long cursor=id;
            while(included.Add(cursor) && parents.ContainsKey(cursor))cursor=parents[cursor];
        }
        // Prepare off-screen. No live controls change until all reads finish and the request is still current.
        var nodes=new Dictionary<long,TreeNode>();var roots=new List<TreeNode>();
        foreach(long id in ordered) {
            if(!included.Contains(id))continue;bool done=Convert.ToBoolean(all[id]["done"]);
            string taskStatus=TaskStatusValue(all[id]);
            nodes[id]=new TaskNode((string)all[id]["title"]){Name=id.ToString(),Tag=id,Checked=done,ReminderCount=TaskReminderTimes(all[id]).Count,
                ForeColor=done && grayCompleted?Color.FromArgb(100,110,125):ForeColor,
                ToolTipText=TaskStatusText(taskStatus)+" · "+(string)all[id]["title"]+(matches.Contains(id)?"":"（为显示匹配子任务或遗留事项保留的父任务）")};
        }
        foreach(long id in ordered) {
            if(!nodes.ContainsKey(id))continue;
            if(parents.ContainsKey(id) && nodes.ContainsKey(parents[id]))nodes[parents[id]].Nodes.Add(nodes[id]);else roots.Add(nodes[id]);
        }
        SortCompletionHierarchy(roots,all);
        ApplyLocalAppearance(nodes,parents);
        NumberTasks(roots,all);
        int groupCount=roots.Count;
        foreach(var pair in nodes) {SharedList owned;reminderSharedLists.TryGetValue(pair.Key,out owned);var taskNode=pair.Value as TaskNode;if(taskNode!=null)taskNode.ReminderCount=DirectTaskReminderCount(all[pair.Key],owned);}
        if(!TaskLoadCurrent(version,context,background))return false;
        if(singleLine.Checked){
            roots=PrepareSingleLineNodes(FlattenTaskNodes(roots,all,parents,sharedLists,matchingTasks,selectedTaskRow),all);
        }
        foreach(var node in roots)tasks.SyncCompletionState(node);
        page=1;
        var visibleRoots=roots.ToArray();
        bool projectChanged=projects.Items.Count!=projectList.Count || !projects.Items.Cast<Project>().Zip(projectList,(a,b)=>a.Id==b.Id && a.Title==b.Title).All(equal=>equal) ||
            (oldProject==null?0:oldProject.Id)!=(project==null?0:project.Id);
        bool treeChanged=!background || !SameTaskTree(tasks.Nodes.Cast<TreeNode>(),visibleRoots);
        // Childless nodes report IsExpanded=false even when the user never collapsed
        // them. Do not carry that state onto children arriving from the web/team sync.
        var expansion=SimpleTaskNodes(tasks.Nodes).Where(node=>node.Nodes.Count>0).ToDictionary(node=>(long)node.Tag,node=>node.IsExpanded);
        taskCache=all;taskParents=parents;taskOrder=order.Positions;taskViewId=order.ViewId;
        if(!filterOnly){filterDataReady=true;filterProjectId=project==null?0:project.Id;filterTaskIds=new List<long>(ordered);filterOrder=order;filterSharedLists=reminderSharedLists;}
        if(projectChanged) {
            rendering=true;projects.BeginUpdate();
            try {
                projects.Items.Clear();projects.Items.AddRange(projectList.Cast<object>().ToArray());
                if(project!=null)projects.SelectedItem=project;
            }finally{projects.EndUpdate();rendering=false;}
        }
        projectsDirty=false;
        if(!filterOnly)filterSnapshotContext=TaskViewContext(false);
        if(treeChanged) {
            InvalidateSimpleOutstanding();hoverTimer.Stop();hoverNode=null;progressTip.Hide(tasks);
            rendering=true;tasks.BeginUpdate();
            try {
                tasks.Nodes.Clear();tasks.Nodes.AddRange(visibleRoots);tasks.ExpandAll();
                foreach(var pair in nodes) {
                    bool expanded;
                    if(singleLine.Checked)pair.Value.Expand();
                    else if(background && expansion.TryGetValue(pair.Key,out expanded)) {if(!expanded)pair.Value.Collapse();}
                    else if(query.Length==0 && collapsedTasks.Contains(pair.Key))pair.Value.Collapse();
                }
                var selected=FindRefreshNode(selectedKey);if(selected!=null)tasks.SelectedNode=selected;
            }finally{tasks.EndUpdate();rendering=false;}
        }
        UpdateSearchCount(searchMatches,searchableCount);
        int previousTotal=total;total=groupCount;
        int visibleCount=singleLine.Checked?visibleRoots.Length:matches.Count;
        string nextStatus=project==null?"请先在网页界面建立项目。":visibleCount==0?(PriorityFilterActive?PriorityFilterEmptyMessage:"没有匹配事项，可调整搜索或显示选项。"):
            singleLine.Checked?visibleCount+" 项":visibleCount+" 项 · "+total+" 个任务组";
        if(!background || treeChanged || projectChanged || previousTotal!=total || status.Text!=nextStatus) {
            if(!background || treeChanged || projectChanged)status.ForeColor=ForeColor;
            SetTaskSummary(nextStatus);
            if(!background || treeChanged || projectChanged)UpdateSimpleModeState();
        }
        InvalidateSimpleOutstanding();
        bool outstandingChanged=!singleLine.Checked && ApplyBackgroundOutstanding(sharedLists);
        tasks.RefreshWrappedLayout();
        if(background) {
            rendering=true;
            try {
                if(singleLine.Checked)tasks.ExpandAll();
                else foreach(var node in SimpleTaskNodes(tasks.Nodes)) {
                    bool expanded;
                    if(expansion.TryGetValue((long)node.Tag,out expanded) && node.Nodes.Count>0 && node.IsExpanded!=expanded) {
                        if(expanded)node.Expand();else node.Collapse();
                    }
                }
            }finally{rendering=false;}
        }
        var restoredSelection=FindRefreshNode(selectedKey);
        if(revealSelection!=null && restoredSelection!=null) {
            rendering=true;
            try {
                for(var ancestor=restoredSelection.Parent;ancestor!=null;ancestor=ancestor.Parent)ancestor.Expand();
                tasks.SelectedNode=restoredSelection;
            } finally {rendering=false;}
            taskSurface.RevealSelection(restoredSelection);
        } else {
            // Hiding or removing a leaf must not retarget keyboard actions to its owner.
            if(selectedKey!="" && tasks.SelectedNode!=restoredSelection)tasks.SelectedNode=restoredSelection;
            var restoredTop=FindRefreshNode(topKey);if(restoredTop!=null && tasks.TopNode!=restoredTop)tasks.TopNode=restoredTop;
        }
        if(background && !projectChanged && (treeChanged || outstandingChanged) && taskSurface.ScrollOffset.Y>2)
            taskSurface.Rebuild(true,keepTopRow:true);
        completedHideRefreshAfterUtc=nextCompletionRefreshUtc;
        return version==taskLoadVersion;
    }
}

// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Collections.Generic;
using System.Linq;
using System.Net;
using System.Text.RegularExpressions;

internal sealed partial class FloatingWindow {
    const string ConcurrentProgressHint="多端修改，需核对";

    // Local comment ids differ on every replica. Only a stable shared id can
    // establish that two live edits descend from the same shared revision.
    static bool ArchivedProgress(Dictionary<string,object> note) {
        object flag;
        return note.TryGetValue("progress_archived",out flag) && flag is bool && (bool)flag;
    }

    sealed class ProgressRevision : IComparable<ProgressRevision> {
        internal readonly Dictionary<string,object> Note;
        internal readonly long Id,Created;
        internal readonly string Day,Lineage,TeamId,Html;
        internal readonly List<string> Parents;
        internal ProgressRevision(Dictionary<string,object> note) {
            Note=note;
            Id=Convert.ToInt64(note["id"]);
            Html=Convert.ToString(note["comment"]);
            var marker=ReadFloatingTeamMarker(Html);
            TeamId=marker==null?"":marker.id;
            Day=DayOf(note);
            if(Day=="" || ClassifyOutstandingComment(Html)!=OutstandingCommentKind.Other) {Day="";return;}
            Parents=TeamMergedIds(Html);
            Created=ProgressCreated(note);
            Lineage=Day+"\0"+TeamIdentityName(ProgressAuthor(note,marker)).ToLowerInvariant();
        }
        public int CompareTo(ProgressRevision other) {
            int order=Created.CompareTo(other.Created);
            if(order==0 && TeamId!="" && other.TeamId!="")order=String.CompareOrdinal(TeamId,other.TeamId);
            return order!=0?order:Id.CompareTo(other.Id);
        }
        internal HashSet<string> Ancestors(Dictionary<string,ProgressRevision> index) {
            var result=new HashSet<string>(StringComparer.Ordinal);
            var pending=new Queue<ProgressRevision>();
            pending.Enqueue(this);
            while(pending.Count>0) {
                foreach(string id in pending.Dequeue().Parents) {
                    if(id==TeamId || result.Contains(id))continue;
                    ProgressRevision parent;
                    // A missing base may already have been cleaned up. A known
                    // non-progress comment or another author/day cannot be a base.
                    if(index.TryGetValue(id,out parent) && parent.Lineage!=Lineage)continue;
                    result.Add(id);
                    if(parent!=null)pending.Enqueue(parent);
                }
            }
            return result;
        }
    }

    // Read-only projection for editor, history and references. Never replace a
    // stored comment with this HTML or use it as the conditional-write digest.
    sealed class ConcurrentProgress : Dictionary<string,object> {
        internal readonly string PrimaryHtml,BranchVersion;
        internal ConcurrentProgress(List<ProgressRevision> heads,HashSet<string> ancestors,
            Dictionary<ProgressRevision,HashSet<string>> parents,Dictionary<string,ProgressRevision> index)
            : base(heads.Last().Note) {
            var primary=heads.Last();
            PrimaryHtml=primary.Html;
            BranchVersion=CommentDigest(String.Join("",heads.Select(head=>CommentDigest(head.Html))));
            var ids=heads.Select(head=>head.Id).Concat(heads.SelectMany(head=>MergedIds(head.Html)))
                .Where(id=>id!=primary.Id).Distinct();
            var teamIds=heads.Select(head=>head.TeamId).Concat(ancestors.OrderBy(id=>id,StringComparer.Ordinal))
                .Where(id=>id!=primary.TeamId).Distinct(StringComparer.Ordinal);
            var parts=heads.Select(head=>SplitProgressReferences(head.Html)).ToList();
            var bodies=parts.Select(part=>ProgressDisplayBody(part.Body));
            this["comment"]="<h3 data-tasktrace-merged=\""+String.Join(",",ids)+"\" data-tasktrace-team-merged=\""+
                WebUtility.HtmlEncode(String.Join(",",teamIds))+"\">每日进展 · "+primary.Day+"</h3>"+
                (MergeConnectedProgress(heads,bodies.ToList(),new ProgressMergeWork(index,parents),0)??MergeBranchBodies(bodies))+
                SerializeProgressReferences(parts.SelectMany(part=>part.References))+
                FloatingTeamMarkerHtml(primary.TeamId,ProgressAuthor(primary.Note));
        }
    }
    static string ProgressBaseVersion(Dictionary<string,object> note) {
        var concurrent=note as ConcurrentProgress;
        return CommentDigest(concurrent==null?(string)note["comment"]:concurrent.PrimaryHtml);
    }

    const string EmptyProgressDay="tasktrace-empty-day-v1";

    // Missing or archived parents can connect two offline edits, but their
    // synthetic bucket is never saved or used to choose a common body.
    static string ProgressConnection(string id,Dictionary<string,ProgressRevision> index) {
        ProgressRevision row;
        return id!=EmptyProgressDay && index.TryGetValue(id,out row) && !ArchivedProgress(row.Note)?id:"";
    }
    static Dictionary<string,object> VisibleProgress(List<ProgressRevision> active,Dictionary<string,ProgressRevision> index) {
        if(active.Count==1 || active[0].TeamId=="" || active[0].Parents.Count==0)return active[0].Note;
        var parents=new Dictionary<ProgressRevision,HashSet<string>>();
        HashSet<string> ancestors;
        var heads=ConnectedProgressHeads(active,index,parents,out ancestors);
        if(heads==null)return active[0].Note;
        return new ConcurrentProgress(heads,ancestors,parents,index);
    }
    static List<ProgressRevision> ConnectedProgressHeads(List<ProgressRevision> active,Dictionary<string,ProgressRevision> index,
        Dictionary<ProgressRevision,HashSet<string>> parents,out HashSet<string> ancestors) {
        ancestors=new HashSet<string>(StringComparer.Ordinal);
        var primary=active[0];
        var links=new Dictionary<string,List<ProgressRevision>>(StringComparer.Ordinal);
        var heads=active.Where(row=>row.TeamId!="").GroupBy(row=>row.TeamId,StringComparer.Ordinal)
            .Select(group=>group.First()).ToList();
        foreach(var head in heads) {
            HashSet<string> ids;
            if(!parents.TryGetValue(head,out ids))parents[head]=ids=head.Ancestors(index);
            if(head==primary && ids.Count==0)return null;
            bool missing=false;
            foreach(string id in ids) {
                string key=ProgressConnection(id,index);
                if(key=="") {
                    if(missing)continue;
                    missing=true;
                }
                List<ProgressRevision> linked;
                if(!links.TryGetValue(key,out linked))links[key]=linked=new List<ProgressRevision>();
                linked.Add(head);
            }
        }
        // A branch can connect two sets that the newest writer alone never
        // saw together. Visit each parent bucket once, regardless of ordering.
        var pending=new Queue<ProgressRevision>();
        var connected=new HashSet<ProgressRevision>{primary};
        pending.Enqueue(primary);
        while(pending.Count!=0) {
            foreach(string id in parents[pending.Dequeue()]) {
                if(!ancestors.Add(id))continue;
                string key=ProgressConnection(id,index);
                List<ProgressRevision> linked;
                if(!links.TryGetValue(key,out linked))continue;
                links.Remove(key);
                foreach(var row in linked)if(connected.Add(row))pending.Enqueue(row);
            }
        }
        if(connected.Count==1)return null;
        heads.RemoveAll(row=>!connected.Contains(row));
        heads.Reverse();
        return heads;
    }

    static List<Dictionary<string,object>> DailyHistory(List<Dictionary<string,object>> notes) {
        var all=notes.Where(note=>note.ContainsKey("id")).GroupBy(note=>Convert.ToInt64(note["id"])).Select(group=>new ProgressRevision(group.First())).ToList();
        var daily=all.Where(row=>row.Day!="" && !ArchivedProgress(row.Note)).ToList();
        var byId=daily.ToDictionary(row=>row.Id);
        var byTeam=all.Where(row=>row.TeamId!="").GroupBy(row=>row.TeamId,StringComparer.Ordinal)
            .ToDictionary(group=>group.Key,group=>group.First(),StringComparer.Ordinal);
        var hidden=new HashSet<long>();
        foreach(var source in daily) {
            ProgressRevision target;
            // Numeric ids are local. Never hide a marked record based on an
            // unrelated id copied from another device's database.
            foreach(long id in MergedIds(source.Html)) {
                if(byId.TryGetValue(id,out target) && target.TeamId=="" && source.Lineage==target.Lineage && source.CompareTo(target)>0)
                    hidden.Add(id);
            }
            foreach(string id in source.Parents) {
                if(id!=source.TeamId && byTeam.TryGetValue(id,out target) && source.Lineage==target.Lineage)
                    hidden.Add(target.Id);
            }
        }
        var shared=new HashSet<string>(daily.Where(row=>row.TeamId!="").Select(row=>row.Lineage));
        var ordered=daily.Where(row=>!hidden.Contains(row.Id)).OrderByDescending(row=>row.Day,StringComparer.Ordinal)
            .ThenByDescending(row=>row).ToList();
        var groups=ordered.ToLookup(row=>row.Lineage);
        var seen=new HashSet<string>();
        var result=new List<Dictionary<string,object>>();
        foreach(var row in ordered) {
            // Preserve legacy local multi-entry days, and the last-version
            // rule for old shared records without a common stable ancestor.
            if(!shared.Contains(row.Lineage))result.Add(row.Note);
            else if(seen.Add(row.Lineage))result.Add(VisibleProgress(groups[row.Lineage].ToList(),byTeam));
        }
        return result;
    }

    // Only remove identical, complete top-level elements. If the fragment has
    // bare text, comments or unmatched tags, keep both full versions instead.
    static bool ProgressLayoutSpace(string body,int start,int end) {
        for(int i=start;i<end;i++)if(" \t\n\f\r".IndexOf(body[i])<0)return false;
        return true;
    }
    static List<string> ProgressBlocks(string body) {
        var blocks=new List<string>();
        var stack=new Stack<string>();
        int start=0;
        foreach(Match token in ProgressTags.Matches(body)) {
            if(stack.Count==0 && token.Index!=start) {
                if(!ProgressLayoutSpace(body,start,token.Index))return null;
                // A space between inline elements is content, not indentation.
                if(blocks.Count>0 && (!CompleteProgressParagraph(blocks[blocks.Count-1]) ||
                    !Regex.IsMatch(token.Value,@"^<p(?=[ \t\n\f\r>])",RegexOptions.IgnoreCase)))return null;
                start=token.Index;
            }
            var tag=Regex.Match(token.Value,@"^<\s*(/?)\s*([a-z][a-z0-9-]*)\b",RegexOptions.IgnoreCase);
            if(!tag.Success)return null;
            string name=tag.Groups[2].Value.ToLowerInvariant();
            if(tag.Groups[1].Value=="/") {
                if(stack.Count==0 || name!=stack.Pop())return null;
            } else if(!token.Value.EndsWith("/>") && !Regex.IsMatch(name,@"^(?:area|base|br|col|embed|hr|img|input|link|meta|param|source|track|wbr)$")) {
                stack.Push(name);
            }
            if(stack.Count!=0)continue;
            int end=token.Index+token.Length;
            blocks.Add(body.Substring(start,end-start));
            start=end;
        }
        return start==body.Length?blocks:null;
    }
    static HashSet<string> SharedProgressAncestors(IEnumerable<HashSet<string>> parents) {
        HashSet<string> common=null;
        foreach(var ids in parents) {
            if(common==null)common=new HashSet<string>(ids,StringComparer.Ordinal);
            else common.IntersectWith(ids);
            if(common.Count==0)break;
        }
        return common;
    }
    // Common ancestors with no child in the same set are the most recent
    // common revisions. Validate the entire shared ancestry without recursion
    // so a cycle cannot quietly supply an unrelated merge baseline.
    static List<string> NearestProgressAncestors(HashSet<string> common,Dictionary<string,ProgressRevision> index) {
        var children=common.ToDictionary(id=>id,id=>0,StringComparer.Ordinal);
        ProgressRevision row;
        foreach(string id in common) {
            if(!index.TryGetValue(id,out row))continue;
            foreach(string parent in row.Parents)if(common.Contains(parent))children[parent]++;
        }
        var nearest=common.Where(id=>children[id]==0).ToList();
        var pending=new Queue<string>(nearest);
        int visited=0;
        while(pending.Count>0) {
            visited++;
            if(!index.TryGetValue(pending.Dequeue(),out row))continue;
            foreach(string parent in row.Parents)if(common.Contains(parent) && --children[parent]==0)pending.Enqueue(parent);
        }
        return visited==common.Count?nearest:null;
    }
    static string OwnProgressBody(ProgressRevision row) {
        return ProgressDisplayBody(SplitProgressReferences(row.Html).Body);
    }
    // One budget for the live merge and all historical rounds and subgroups.
    // If the graph is malformed or too large, show the original alternatives.
    sealed class ProgressMergeWork {
        internal readonly Dictionary<string,ProgressRevision> Index;
        internal readonly Dictionary<ProgressRevision,HashSet<string>> Parents;
        internal bool Aborted;
        int remaining=256;
        internal ProgressMergeWork(Dictionary<string,ProgressRevision> index,Dictionary<ProgressRevision,HashSet<string>> parents=null) {
            Index=index;
            Parents=parents??new Dictionary<ProgressRevision,HashSet<string>>();
        }
        internal bool Take() {
            if(remaining--<=0)Aborted=true;
            return !Aborted;
        }
    }
    // Reconstruct what the writers saw, including subgroups of siblings who
    // shared a newer baseline than an offline contributor. A missing older
    // ancestor allows joining known connected siblings without a text base.
    static string CommonProgressBody(HashSet<string> common,ProgressMergeWork work,int depth=0) {
        if(common.Count==0 || work.Aborted)return null;
        var nearest=NearestProgressAncestors(common,work.Index);
        if(nearest==null){work.Aborted=true;return null;}
        if(nearest.Count==0 || nearest.Any(id=>id==EmptyProgressDay || !work.Index.ContainsKey(id)))return null;
        if(nearest.Count==1)return OwnProgressBody(work.Index[nearest[0]]);
        if(depth>=32){work.Aborted=true;return null;}
        var layer=nearest.Select(id=>work.Index[id]).OrderByDescending(row=>row).ToList();
        HashSet<string> ignored;
        var heads=ConnectedProgressHeads(layer,work.Index,work.Parents,out ignored);
        if(heads==null || heads.Count!=layer.Count)return null;
        return MergeConnectedProgress(heads,heads.Select(OwnProgressBody).ToList(),work,depth+1);
    }
    // A revision seen by a single writer cannot define a shared branch.
    // An extra private parent must not split a review from its other editors.
    static string ProgressForkKey(HashSet<string> history,HashSet<string> sharedBySome,ProgressMergeWork work) {
        var forks=history.Where(id=>{
            if(!sharedBySome.Contains(id))return false;
            ProgressRevision row;
            return !work.Index.TryGetValue(id,out row) ||
                !row.Parents.Any(earlier=>history.Contains(earlier) && sharedBySome.Contains(earlier));
        });
        return String.Join("",forks.OrderBy(id=>id,StringComparer.Ordinal).Select(id=>id.Length+":"+id));
    }
    // A review and either side can each have concurrent edits. Representatives
    // are safe only when all members of both groups saw every shared parent.
    static int ProgressReviewGroup(List<ProgressRevision> heads,List<int[]> groups,Dictionary<string,int> counts,ProgressMergeWork work) {
        if(groups.Count<3)return -1;
        var first=new Dictionary<string,int>(StringComparer.Ordinal);
        var links=new int[groups.Count];
        int required=0;
        for(int i=0;i<groups.Count;i++) {
            var seen=new HashSet<string>(StringComparer.Ordinal);
            foreach(int member in groups[i])foreach(string id in work.Parents[heads[member]]) {
                int count,other;
                if(!counts.TryGetValue(id,out count) || count<2 || !seen.Add(id))continue;
                if(!first.TryGetValue(id,out other)){first[id]=i;continue;}
                if(other<0 || count!=groups[other].Length+groups[i].Length)return -1;
                first[id]=-1;
                links[other]++;
                links[i]++;
                required++;
            }
        }
        int index=Array.IndexOf(links,required);
        return index<0 || links.Contains(0)?-1:groups[index][0];
    }
    static bool MergeReviewedProgress(List<ProgressRevision> heads,List<string> bodies,List<int[]> groups,int reviewer,ProgressMergeWork work,int depth) {
        if((ProgressBlocks(bodies[reviewer])??new List<string>()).Count==0)return false;
        var participants=groups.Select(group=>group[0]).ToArray();
        var alternatives=new List<string>();
        foreach(int i in participants) {
            if(i==reviewer)continue;
            if(!work.Take() || depth>=32){work.Aborted=true;return false;}
            var common=SharedProgressAncestors(new[]{work.Parents[heads[i]],work.Parents[heads[reviewer]]});
            string basis=CommonProgressBody(common,work,depth+1);
            if(work.Aborted || String.IsNullOrEmpty(basis) || (ProgressBlocks(basis)??new List<string>()).Count==0)return false;
            alternatives.Add(MergeBranchBodies(new[]{bodies[Math.Min(i,reviewer)],bodies[Math.Max(i,reviewer)]},basis));
        }
        bodies[participants[0]]=MergeBranchBodies(alternatives,bodies[reviewer]);
        foreach(int i in participants.Skip(1))bodies[i]=null;
        return true;
    }
    static string MergeConnectedProgress(List<ProgressRevision> heads,List<string> bodies,ProgressMergeWork work,int depth,bool requireBasis=false) {
        if(depth>32){work.Aborted=true;return null;}
        if(!work.Take())return null;
        var parents=work.Parents;
        var common=SharedProgressAncestors(heads.Select(row=>parents[row]));
        string original=CommonProgressBody(common,work,depth);
        if(work.Aborted || (requireBasis && String.IsNullOrEmpty(original)))return null;
        if(heads.Count>=3 && heads.Any(row=>parents[row].Count!=common.Count)) {
            var counts=new Dictionary<string,int>(StringComparer.Ordinal);
            foreach(var head in heads)foreach(string id in parents[head]) {
                if(common.Contains(id))continue;
                int count;
                counts.TryGetValue(id,out count);
                counts[id]=count+1;
            }
            var sharedBySome=new HashSet<string>(counts.Where(pair=>pair.Value>1).Select(pair=>pair.Key),StringComparer.Ordinal);
            var groups=Enumerable.Range(0,heads.Count)
                .GroupBy(i=>ProgressForkKey(parents[heads[i]],sharedBySome,work),StringComparer.Ordinal)
                .Where(group=>group.Key!="").Select(group=>group.ToArray()).ToList();
            int reviewer=ProgressReviewGroup(heads,groups,counts,work);
            foreach(var group in groups) {
                if(group.Length<2 || group.Length==heads.Count)continue;
                string merged=MergeConnectedProgress(group.Select(i=>heads[i]).ToList(),group.Select(i=>bodies[i]).ToList(),work,depth+1,true);
                if(work.Aborted)return null;
                if(merged==null){reviewer=-1;continue;}
                bodies[group[0]]=merged;
                foreach(int i in group.Skip(1))bodies[i]=null;
            }
            if(reviewer>=0)MergeReviewedProgress(heads,bodies,groups,reviewer,work,depth);
            if(work.Aborted)return null;
        }
        return MergeBranchBodies(bodies.Where(body=>body!=null),original);
    }
    static string JoinProgressAlternatives(List<List<string>> groups) {
        int start=0,end=0,length=groups.Min(group=>group.Count);
        var first=groups[0];
        while(start<length && groups.All(group=>group[start]==first[start]))start++;
        while(start+end<length && groups.All(group=>group[group.Count-end-1]==first[first.Count-end-1]))end++;
        return String.Join("",first.Take(start).Concat(groups.SelectMany(group=>group.Skip(start).Take(group.Count-start-end)))
            .Concat(first.Skip(first.Count-end)));
    }

    // Match only whole, unique blocks that stay in order on both sides.
    // This separates independent edits without guessing where a moved or
    // repeated paragraph belongs, or building a quadratic comparison table.
    sealed class ProgressEdit {
        internal int Start,End,Order,Offset,Length;
    }
    static ProgressEdit ProgressGap(List<string> original,List<string> group,int order,int start,int end,int head,int tail) {
        while(start<end && head<tail && original[start]==group[head]){start++;head++;}
        while(start<end && head<tail && original[end-1]==group[tail-1]){end--;tail--;}
        return new ProgressEdit{Start=start,End=end,Order=order,Offset=head,Length=tail-head};
    }
    static Dictionary<string,int> UniqueProgressBlocks(List<string> blocks,int start,int end) {
        var positions=new Dictionary<string,int>(StringComparer.Ordinal);
        for(int i=start;i<end;i++)positions[blocks[i]]=positions.ContainsKey(blocks[i])?-1:i;
        return positions;
    }
    static void SplitProgressEdits(List<string> original,List<string> group,int order,List<ProgressEdit> changes) {
        var whole=ProgressGap(original,group,order,0,original.Count,0,group.Count);
        if(whole.End-whole.Start<2 || whole.Length<2) {
            if(whole.Start!=whole.End || whole.Length>0)changes.Add(whole);
            return;
        }
        int a=whole.Start,b=whole.Offset,tail=b+whole.Length;
        var left=UniqueProgressBlocks(original,a,whole.End);
        var right=UniqueProgressBlocks(group,b,tail);
        var matches=new List<KeyValuePair<int,int>>();
        for(int i=a;i<whole.End;i++) {
            int j;
            if(left[original[i]]==i && right.TryGetValue(original[i],out j) && j>=0)
                matches.Add(new KeyValuePair<int,int>(i,j));
        }
        int[] after=new int[matches.Count+1];
        after[matches.Count]=tail;
        for(int i=matches.Count-1;i>=0;i--)after[i]=Math.Min(after[i+1],matches[i].Value);
        int highest=-1;
        for(int i=0;i<=matches.Count;i++) {
            int end=whole.End,next=tail;
            if(i<matches.Count) {
                end=matches[i].Key;
                next=matches[i].Value;
                bool ordered=next>highest && next<after[i+1];
                highest=Math.Max(highest,next);
                if(!ordered)continue;
            }
            if(a<end || b<next) {
                var change=ProgressGap(original,group,order,a,end,b,next);
                if(change.Start!=change.End || change.Length>0)changes.Add(change);
            }
            a=end+1;
            b=next+1;
        }
    }
    static bool CompleteProgressParagraph(string block) {
        return Regex.IsMatch(block,@"^<p(?=[ \t\n\f\r>])",RegexOptions.IgnoreCase) &&
            block.EndsWith("</p>",StringComparison.OrdinalIgnoreCase);
    }

    // A two-paragraph edit overlapping just one changed paragraph must not
    // bring back its unchanged neighbor. Align at real edit boundaries only:
    // keep equally wide alternatives together, and never guess about moves.
    static List<ProgressEdit> AlignProgressEdits(List<string> original,List<List<string>> groups,List<ProgressEdit> edits) {
        if(edits.Count<2 || !edits.Any(edit=>edit.End-edit.Start>1))return edits;
        var cuts=new bool[original.Count+1];
        foreach(var edit in edits)cuts[edit.Start]=cuts[edit.End]=true;
        var source=UniqueProgressBlocks(original,0,original.Count);
        var positions=new Dictionary<string,int>[groups.Count];
        var aligned=new List<ProgressEdit>();
        foreach(var edit in edits) {
            int span=edit.End-edit.Start;
            if(span<2 || (edit.Length!=0 && edit.Length!=span)) {aligned.Add(edit);continue;}
            var group=groups[edit.Order];
            var target=positions[edit.Order]??(positions[edit.Order]=UniqueProgressBlocks(group,0,group.Count));
            bool simple=true;
            for(int i=edit.Start;i<edit.End && simple;i++) {
                string old=original[i];
                simple=source[old]==i && !target.ContainsKey(old) && CompleteProgressParagraph(old);
                if(simple && edit.Length!=0) {
                    int at=edit.Offset+i-edit.Start;
                    string next=group[at];
                    simple=target[next]==at && !source.ContainsKey(next) && CompleteProgressParagraph(next);
                }
            }
            if(!simple){aligned.Add(edit);continue;}
            int start=edit.Start;
            for(int i=start+1;i<=edit.End;i++) {
                if(!cuts[i])continue;
                aligned.Add(new ProgressEdit{Start=start,End=i,Order=edit.Order,
                    Offset=edit.Offset+(edit.Length==0?0:start-edit.Start),Length=edit.Length==0?0:i-start});
                start=i;
            }
        }
        return aligned;
    }

    // Images added only before or after the same plain text can be composed
    // with one text correction. Paragraphs with existing images or line
    // breaks are handled separately by MergeProgressLines.
    static string MergeProgressEdgeImages(string original,List<List<string>> choices) {
        if(!CompleteProgressParagraph(original))return null;
        var opening=ProgressTags.Match(original);
        if(!opening.Success || opening.Length+4>=original.Length)return null;
        string prior=original.Substring(opening.Length,original.Length-opening.Length-4);
        if(prior.Contains("<") || String.IsNullOrWhiteSpace(WebUtility.HtmlDecode(prior)))return null;
        string updated=prior;
        var before=new System.Text.StringBuilder();
        var after=new System.Text.StringBuilder();
        foreach(var option in choices) {
            if(option.Count!=1)return null;
            string block=option[0];
            if(!block.StartsWith(opening.Value,StringComparison.Ordinal) || !CompleteProgressParagraph(block))return null;
            string inner=block.Substring(opening.Length,block.Length-opening.Length-4);
            int start=0,end=inner.Length,offset=0;
            foreach(Match image in ProgressTags.Matches(inner)) {
                if(!Regex.IsMatch(image.Value,@"^<img(?=[ \t\n\f\r/>])",RegexOptions.IgnoreCase))return null;
                if(image.Index==start)start+=image.Length;
                else if(end==inner.Length)end=image.Index;
                else if(image.Index!=offset)return null;
                offset=image.Index+image.Length;
            }
            if(end<inner.Length && offset!=inner.Length)return null;
            string text=inner.Substring(start,end-start);
            if(text.Contains("<") || String.IsNullOrWhiteSpace(WebUtility.HtmlDecode(text)))return null;
            if(text!=prior) {
                if(updated!=prior && text!=updated)return null;
                updated=text;
            }
            before.Append(inner,0,start);
            after.Append(inner,end,inner.Length-end);
        }
        if(before.Length+after.Length==0)return null;
        return opening.Value+before+updated+after+original.Substring(original.Length-4);
    }
    static string BranchImageKey(string tag) {
        string src=ReferenceAttribute(tag,"data-tasktrace-src");
        if(String.IsNullOrEmpty(src))src=ReferenceAttribute(tag,"data-src");
        if(String.IsNullOrEmpty(src))src=ReferenceAttribute(tag,"src")??"";
        var match=Regex.Match(src,@"/api/v[12]/tasks/(\d+)/attachments/(\d+)",RegexOptions.IgnoreCase);
        return match.Success?match.Groups[1].Value+":"+match.Groups[2].Value:src;
    }
    // Each line starts and ends with a run of pictures (even slots), alternating
    // with text. Blank and picture-only lines still have three slots. A bare
    // line break is kept verbatim between lines, also at an odd index.
    static List<string> ProgressLineSlots(string block,string opening,Dictionary<string,int> positions) {
        if(!CompleteProgressParagraph(block) || !block.StartsWith(opening,StringComparison.Ordinal))return null;
        var slots=new List<string>();
        int cursor=opening.Length,images=cursor,lineStart=0;
        foreach(Match tag in ProgressTags.Matches(block,cursor)) {
            if(tag.Index>cursor) {
                string text=block.Substring(cursor,tag.Index-cursor);
                if(text.Contains("<"))return null;
                slots.Add(block.Substring(images,cursor-images));
                slots.Add(text);
                images=tag.Index;
            }
            cursor=tag.Index+tag.Length;
            if(Regex.IsMatch(tag.Value,@"^<img(?=[ \t\n\f\r/>])",RegexOptions.IgnoreCase)) {
                string key=BranchImageKey(tag.Value);
                int at;
                if(key=="" || (positions.TryGetValue(key,out at) && at!=slots.Count))return null;
                positions[key]=slots.Count;
                continue;
            }
            bool closing=cursor==block.Length && tag.Value.Equals("</p>",StringComparison.OrdinalIgnoreCase);
            if(!closing && !Regex.IsMatch(tag.Value,@"^<br[ \t\n\f\r]*/?>$",RegexOptions.IgnoreCase))return null;
            slots.Add(block.Substring(images,tag.Index-images));
            if(slots.Count==lineStart+1) {slots.Add("");slots.Add("");}
            if(closing)return slots;
            slots.Add(tag.Value);
            images=cursor;
            lineStart=slots.Count;
        }
        return null;
    }
    static string MergeProgressLines(string original,List<List<string>> choices,bool caption=false) {
        if(!CompleteProgressParagraph(original))return null;
        var opening=ProgressTags.Match(original);
        if(!opening.Success || (!caption && original.IndexOf('<',opening.Length)>=original.Length-4))return null;
        var positions=new Dictionary<string,int>(StringComparer.Ordinal);
        var prior=ProgressLineSlots(original,opening.Value,positions);
        if(prior==null)return null;
        var from=new HashSet<string>(prior,StringComparer.Ordinal);
        var merged=prior.ToArray();
        foreach(var option in choices) {
            if(option.Count!=1)return null;
            var next=ProgressLineSlots(option[0],opening.Value,positions);
            if(next==null || next.Count!=prior.Count)return null;
            for(int i=0;i<prior.Count;i++) {
                string value=next[i];
                if(value==prior[i] || value==merged[i])continue;
                // Reject changes to break positions, moved values and competing edits.
                if(i%2==1 && (value.StartsWith("<",StringComparison.Ordinal) || prior[i].StartsWith("<",StringComparison.Ordinal)))return null;
                if((value.Length!=0 && from.Contains(value)) || merged[i]!=prior[i])return null;
                merged[i]=value;
            }
        }
        for(int i=0;i<merged.Length;i++) {
            string value=merged[i];
            if(value.Length==0)continue;
            if(i%2==0 || (!value.StartsWith("<",StringComparison.Ordinal) && !String.IsNullOrWhiteSpace(WebUtility.HtmlDecode(value))))
                return opening.Value+String.Join("",merged)+original.Substring(original.Length-4);
        }
        return null;
    }
    // A writer can add a line while another edits an earlier caption.
    // Use the same unique paragraph anchors as the outstanding editor.
    static string MergeIndependentLines(string original,List<List<string>> choices,bool mergeCaptions=false) {
        if(!CompleteProgressParagraph(original) || choices.Any(group=>group.Count!=1))return null;
        var opening=ProgressTags.Match(original);
        if(!opening.Success)return null;
        string separator=null;
        var positions=new Dictionary<string,int>(StringComparer.Ordinal);
        var photos=new Dictionary<string,int>(StringComparer.Ordinal);
        List<string> keys=null;
        string[] source=null,merged=null;
        foreach(var block in new[]{original}.Concat(choices.Select(group=>group[0]))) {
            var parts=ProgressLineSlots(block,opening.Value,new Dictionary<string,int>(StringComparer.Ordinal));
            if(parts==null)return null;
            var lines=new List<string>();
            int from=0;
            for(int i=1;i<parts.Count;i+=2) {
                if(!parts[i].StartsWith("<",StringComparison.Ordinal))continue;
                if(separator!=null && separator!=parts[i])return null;
                separator=parts[i];
                lines.Add("<p>"+String.Concat(parts.GetRange(from,i-from))+"</p>");
                from=i+1;
            }
            lines.Add("<p>"+String.Concat(parts.GetRange(from,parts.Count-from))+"</p>");
            if(keys==null)keys=lines.Select(OutstandingBlockKey).ToList();
            var slots=AlignOutstandingParagraphs(keys,lines,positions,true);
            if(slots==null)return null;
            if(source==null){source=slots;merged=(string[])source.Clone();}
            for(int i=0;i<slots.Length;i++) {
                foreach(Match image in ProgressTags.Matches(slots[i])) {
                    if(!Regex.IsMatch(image.Value,@"^<img\b",RegexOptions.IgnoreCase))continue;
                    string key=BranchImageKey(image.Value);
                    int prior;
                    if(photos.TryGetValue(key,out prior) && prior!=i)return null;
                    photos[key]=i;
                }
                if(slots[i]==source[i] || slots[i]==merged[i])continue;
                if(merged[i]==source[i]){merged[i]=slots[i];continue;}
                // A plain caption and its edge images have independent slots.
                // Never combine two conflicting captions or a missing line.
                if(mergeCaptions && i%2==1 && AnchorProgressParagraph(source[i]) &&
                    AnchorProgressParagraph(merged[i]) && AnchorProgressParagraph(slots[i])) {
                    var versions=new List<List<string>>{new List<string>{merged[i]},new List<string>{slots[i]}};
                    string line=MergeProgressLines(source[i],versions,true);
                    if(line==null)return null;
                    merged[i]=line;
                    continue;
                }
                if(i!=0 && i!=slots.Length-1)return null;
                string joined=JoinOutstandingInsertions(merged[i],slots[i],true);
                if(joined==null)return null;
                var keysInRun=new HashSet<string>(StringComparer.Ordinal);
                foreach(string line in ProgressBlocks(joined)) {
                    if(!AnchorProgressParagraph(line) && !line.Contains("<img"))return null;
                    foreach(Match part in ProgressTags.Matches(line)) {
                        if(Regex.IsMatch(part.Value,@"^<img\b",RegexOptions.IgnoreCase) && !keysInRun.Add(BranchImageKey(part.Value)))return null;
                    }
                }
                merged[i]=joined;
            }
        }
        if(separator==null)return null;
        string output=String.Concat(merged);
        if(output.Length<=7)return null;
        string content=output.Substring(3,output.Length-7).Replace("</p><p>",separator);
        if(!content.Contains("<img") && String.IsNullOrWhiteSpace(WebUtility.HtmlDecode(content.Replace(separator,""))))return null;
        return opening.Value+content+original.Substring(original.Length-4);
    }

    static string CompetingProgressEdits(List<string> original,List<List<string>> groups,List<ProgressEdit> edits,int start,int end) {
        var choices=new List<List<string>>();
        var seen=new HashSet<string>(StringComparer.Ordinal);
        foreach(var writer in edits.GroupBy(edit=>edit.Order).OrderBy(writer=>writer.Key)) {
            int cursor=start;
            var blocks=new List<string>();
            foreach(var change in writer) {
                blocks.AddRange(original.GetRange(cursor,change.Start-cursor));
                blocks.AddRange(groups[writer.Key].GetRange(change.Offset,change.Length));
                cursor=change.End;
            }
            blocks.AddRange(original.GetRange(cursor,end-cursor));
            if(seen.Add(String.Join("",blocks)))choices.Add(blocks);
        }
        if(end==start+1) {
            string combined=MergeProgressEdgeImages(original[start],choices)??MergeProgressLines(original[start],choices)??MergeIndependentLines(original[start],choices);
            if(combined!=null)return combined;
        }
        return JoinProgressAlternatives(choices);
    }
    static bool AnchorProgressParagraph(string block) {
        return CompleteProgressParagraph(block) && !String.IsNullOrWhiteSpace(WebUtility.HtmlDecode(ProgressTags.Replace(block,"")));
    }
    // An editor may have continued typing after a shared insertion.
    // Accept a longer edge only for unique new plain paragraphs.
    static int ProgressInsertionEdge(List<string> anchor,List<string> candidate,HashSet<string> known,bool left) {
        if(anchor.Count==0)return 0;
        var shorter=anchor.Count<=candidate.Count?anchor:candidate;
        var longer=anchor.Count<=candidate.Count?candidate:anchor;
        bool prefix=longer.Take(shorter.Count).SequenceEqual(shorter);
        bool suffix=longer.Skip(longer.Count-shorter.Count).SequenceEqual(shorter);
        if(anchor.Count<=candidate.Count && (left?prefix:suffix))return anchor.Count;
        if(!prefix && !suffix)return 0;
        var seen=new HashSet<string>(StringComparer.Ordinal);
        foreach(string block in longer) {
            if(known.Contains(block) || !seen.Add(block) || !block.StartsWith("<p>",StringComparison.Ordinal) ||
                block.Count(ch=>ch=='<')!=2 || !AnchorProgressParagraph(block))return 0;
        }
        return candidate.Count;
    }
    // If the end of a replacement also occurs as an independent insertion
    // at that exact gap, keep it once. Empty and pre-existing rows are not anchors.
    static List<ProgressEdit> AlignProgressInsertions(List<string> original,List<List<string>> groups,List<ProgressEdit> edits) {
        var gaps=new Dictionary<int,List<string>>();
        var known=new HashSet<string>(original,StringComparer.Ordinal);
        var split=new List<ProgressEdit>();
        foreach(var edit in edits) {
            var group=groups[edit.Order];
            if(edit.End-edit.Start==1 && edit.Length>=3) {
                string anchor=original[edit.Start];
                int at=group.IndexOf(anchor,edit.Offset,edit.Length),tail=edit.Offset+edit.Length;
                if(at>edit.Offset && at+1<tail && group.LastIndexOf(anchor,tail-1,edit.Length)==at && AnchorProgressParagraph(anchor)) {
                    split.Add(new ProgressEdit{Start=edit.Start,End=edit.Start,Order=edit.Order,Offset=edit.Offset,Length=at-edit.Offset});
                    split.Add(new ProgressEdit{Start=edit.End,End=edit.End,Order=edit.Order,Offset=at+1,Length=tail-at-1});
                    continue;
                }
            }
            split.Add(edit);
        }
        if(!split.Any(e=>e.Start!=e.End && e.Length>e.End-e.Start))return split;
        foreach(var edit in split.Where(e=>e.Start==e.End)) {
            var items=groups[edit.Order].GetRange(edit.Offset,edit.Length);
            List<string> old;
            if((gaps.TryGetValue(edit.Start,out old) && !old.SequenceEqual(items)) ||
                items.Any(item=>known.Contains(item) || !AnchorProgressParagraph(item)))items.Clear();
            gaps[edit.Start]=items;
        }
        var aligned=new List<ProgressEdit>();
        foreach(var edit in split) {
            int room=edit.Length-(edit.End-edit.Start);
            if(edit.Start==edit.End || room<=0){aligned.Add(edit);continue;}
            List<string> prefix,suffix;
            var blocks=groups[edit.Order];
            int head=edit.Offset,tail=edit.Offset+edit.Length;
            int left=gaps.TryGetValue(edit.Start,out prefix)?ProgressInsertionEdge(prefix,blocks.GetRange(head,room),known,true):0;
            int right=gaps.TryGetValue(edit.End,out suffix)?ProgressInsertionEdge(suffix,blocks.GetRange(tail-room,room),known,false):0;
            if(left+right>room){aligned.Add(edit);continue;}
            if(left>0)aligned.Add(new ProgressEdit{Start=edit.Start,End=edit.Start,Order=edit.Order,Offset=head,Length=left});
            edit.Offset+=left;
            edit.Length-=left+right;
            aligned.Add(edit);
            if(right>0)aligned.Add(new ProgressEdit{Start=edit.End,End=edit.End,Order=edit.Order,Offset=tail-right,Length=right});
        }
        return aligned;
    }
    static string MergeProgressEdits(List<string> original,List<List<string>> groups) {
        if(original==null || original.Count==0)return JoinProgressAlternatives(groups);
        var changes=new List<ProgressEdit>();
        for(int i=0;i<groups.Count;i++)SplitProgressEdits(original,groups[i],i,changes);
        changes=AlignProgressInsertions(original,groups,changes);
        changes=AlignProgressEdits(original,groups,changes).OrderBy(edit=>edit.Start).ThenBy(edit=>edit.End).ToList();
        var result=new List<string>();
        int cursor=0;
        for(int i=0;i<changes.Count;) {
            var first=changes[i];
            int start=first.Start,end=first.End,next=i+1;
            while(next<changes.Count && (changes[next].Start<end ||
                (start==end && changes[next].Start==end && changes[next].End==end))) {
                end=Math.Max(end,changes[next].End);
                next++;
            }
            result.AddRange(original.GetRange(cursor,start-cursor));
            if(next==i+1)result.AddRange(groups[first.Order].GetRange(first.Offset,first.Length));
            else result.Add(CompetingProgressEdits(original,groups,changes.GetRange(i,next-i),start,end));
            i=next;
            cursor=end;
        }
        result.AddRange(original.GetRange(cursor,original.Count-cursor));
        string joined=String.Join("",result);
        return joined.Length==0?JoinProgressAlternatives(groups):joined;
    }
    static string MergeBranchBodies(IEnumerable<string> versions,string original=null) {
        var bodies=versions.Distinct(StringComparer.Ordinal).ToList();
        string body=String.Join("",bodies);
        if(bodies.Count>1) {
            var groups=bodies.Select(ProgressBlocks).ToList();
            if(groups.All(group=>group!=null))body=MergeProgressEdits(original==null?null:ProgressBlocks(original),groups);
        }
        var images=new HashSet<string>(StringComparer.Ordinal);
        return ProgressTags.Replace(body,delegate(Match token) {
            if(!Regex.IsMatch(token.Value,@"^<img\b",RegexOptions.IgnoreCase))return token.Value;
            string key=BranchImageKey(token.Value);
            return key!="" && images.Add(key)?token.Value:"";
        });
    }
}

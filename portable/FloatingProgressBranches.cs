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
    sealed class ProgressRevision : IComparable<ProgressRevision> {
        internal readonly Dictionary<string,object> Note;
        internal readonly long Id,Created;
        internal readonly string Day,Lineage,TeamId,Html;
        internal ProgressRevision(Dictionary<string,object> note) {
            Note=note;
            Id=Convert.ToInt64(note["id"]);
            Html=Convert.ToString(note["comment"]);
            var marker=ReadFloatingTeamMarker(Html);
            TeamId=marker==null?"":marker.id;
            Day=DayOf(note);
            if(Day=="" || IsSharedComment(Html)) {Day="";return;}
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
                foreach(string id in TeamMergedIds(pending.Dequeue().Html)) {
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
        internal ConcurrentProgress(List<ProgressRevision> heads,HashSet<string> ancestors,string original)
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
                MergeBranchBodies(bodies,original)+SerializeProgressReferences(parts.SelectMany(part=>part.References))+
                FloatingTeamMarkerHtml(primary.TeamId,ProgressAuthor(primary.Note));
        }
    }
    static string ProgressBaseVersion(Dictionary<string,object> note) {
        var concurrent=note as ConcurrentProgress;
        return CommentDigest(concurrent==null?(string)note["comment"]:concurrent.PrimaryHtml);
    }

    static Dictionary<string,object> VisibleProgress(List<ProgressRevision> active,Dictionary<string,ProgressRevision> index) {
        var primary=active[0];
        if(active.Count==1 || primary.TeamId=="")return primary.Note;
        var shared=primary.Ancestors(index);
        if(shared.Count==0)return primary.Note;
        var ancestors=new HashSet<string>(shared,StringComparer.Ordinal);
        var common=new HashSet<string>(shared,StringComparer.Ordinal);
        var included=new HashSet<string>(StringComparer.Ordinal){primary.TeamId};
        var heads=new List<ProgressRevision>{primary};
        foreach(var candidate in active.Skip(1)) {
            if(candidate.TeamId=="" || included.Contains(candidate.TeamId))continue;
            var parents=candidate.Ancestors(index);
            if(!parents.Overlaps(shared))continue;
            included.Add(candidate.TeamId);
            ancestors.UnionWith(parents);
            common.IntersectWith(parents);
            heads.Add(candidate);
        }
        if(heads.Count==1)return primary.Note;
        heads.Reverse();
        return new ConcurrentProgress(heads,ancestors,CommonProgressBody(common,index));
    }

    static List<Dictionary<string,object>> DailyHistory(List<Dictionary<string,object>> notes) {
        var all=notes.Where(note=>note.ContainsKey("id")).GroupBy(note=>Convert.ToInt64(note["id"])).Select(group=>new ProgressRevision(group.First())).ToList();
        var daily=all.Where(row=>row.Day!="").ToList();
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
            foreach(string id in TeamMergedIds(source.Html)) {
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
    static List<string> ProgressBlocks(string body) {
        var blocks=new List<string>();
        var stack=new Stack<string>();
        int start=0;
        foreach(Match token in ProgressTags.Matches(body)) {
            if(stack.Count==0 && token.Index!=start)return null;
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
    // A missing or ambiguous common ancestor is evidence of concurrent
    // edits, but does not provide a safe basis for paragraph removals.
    static string CommonProgressBody(HashSet<string> common,Dictionary<string,ProgressRevision> index) {
        var older=new HashSet<string>(StringComparer.Ordinal);
        ProgressRevision row;
        foreach(string id in common) {
            if(index.TryGetValue(id,out row))older.UnionWith(TeamMergedIds(row.Html));
        }
        common.ExceptWith(older);
        if(common.Count!=1 || !index.TryGetValue(common.Single(),out row))return null;
        return ProgressDisplayBody(SplitProgressReferences(row.Html).Body);
    }
    static string JoinProgressAlternatives(List<List<string>> groups) {
        int start=0,end=0,length=groups.Min(group=>group.Count);
        var first=groups[0];
        while(start<length && groups.All(group=>group[start]==first[start]))start++;
        while(start+end<length && groups.All(group=>group[group.Count-end-1]==first[first.Count-end-1]))end++;
        return String.Join("",first.Take(start).Concat(groups.SelectMany(group=>group.Skip(start).Take(group.Count-start-end)))
            .Concat(first.Skip(first.Count-end)));
    }

    // Work on complete top-level elements only. Each branch has one
    // replacement interval after trimming its unchanged prefix and suffix.
    sealed class ProgressEdit {
        internal int Start,End,Order;
    }
    static string MergeProgressEdits(List<string> original,List<List<string>> groups) {
        if(original==null || original.Count==0)return JoinProgressAlternatives(groups);
        var changes=new List<ProgressEdit>();
        for(int i=0;i<groups.Count;i++) {
            var group=groups[i];
            int start=0,end=original.Count,tail=group.Count;
            while(start<end && start<tail && original[start]==group[start])start++;
            while(start<end && start<tail && original[end-1]==group[tail-1]){end--;tail--;}
            if(start!=end || start!=tail)changes.Add(new ProgressEdit{Start=start,End=end,Order=i});
        }
        changes=changes.OrderBy(edit=>edit.Start).ThenBy(edit=>edit.End).ToList();
        var result=new List<string>();
        int cursor=0;
        for(int i=0;i<changes.Count;) {
            int start=changes[i].Start,end=changes[i].End,next=i+1;
            while(next<changes.Count && changes[next].Start<end) {
                end=Math.Max(end,changes[next].End);
                next++;
            }
            result.AddRange(original.GetRange(cursor,start-cursor));
            // Only combine the competing region. Leave unrelated edits in
            // place and display all alternatives in stable revision order.
            var choices=new List<List<string>>();
            foreach(var edit in changes.GetRange(i,next-i).OrderBy(edit=>edit.Order)) {
                var group=groups[edit.Order];
                choices.Add(group.GetRange(start,group.Count-(original.Count-end)-start));
            }
            result.Add(JoinProgressAlternatives(choices));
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
            string src=ReferenceAttribute(token.Value,"data-tasktrace-src")??ReferenceAttribute(token.Value,"data-src")??ReferenceAttribute(token.Value,"src")??"";
            var match=Regex.Match(src,@"/api/v[12]/tasks/(\d+)/attachments/(\d+)",RegexOptions.IgnoreCase);
            string key=match.Success?match.Groups[1].Value+":"+match.Groups[2].Value:src;
            return key!="" && images.Add(key)?token.Value:"";
        });
    }
}

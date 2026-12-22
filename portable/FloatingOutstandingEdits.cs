// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Collections.Generic;
using System.Linq;
using System.Threading;
using System.Text.RegularExpressions;

internal sealed partial class FloatingWindow {
    sealed class OutstandingWriteLock {
        internal readonly SemaphoreSlim Semaphore=new SemaphoreSlim(1,1);
        internal int Users;
    }

    readonly Dictionary<long,OutstandingWriteLock> outstandingWriteGates=new Dictionary<long,OutstandingWriteLock>();

    OutstandingWriteLock RetainOutstandingWriteLock(long taskId) {
        OutstandingWriteLock gate;
        if(!outstandingWriteGates.TryGetValue(taskId,out gate))
            outstandingWriteGates.Add(taskId,gate=new OutstandingWriteLock());
        gate.Users++;
        return gate;
    }

    void ReleaseOutstandingWriteLock(long taskId,OutstandingWriteLock gate,bool acquired=true) {
        if(acquired)gate.Semaphore.Release();
        if(--gate.Users!=0)return;
        outstandingWriteGates.Remove(taskId);
        gate.Semaphore.Dispose();
    }
    const string OutstandingStateConflict="这条遗留事项的完成状态已在其他窗口修改，请刷新后核对。";
    // A member can reopen and complete the same item again while it still
    // appears checked here. Compare the instant, including sub-second changes.
    static bool SameOutstandingState(PendingItem current,bool done,string completedAt) {
        if(current.Done!=done)return false;
        if((current.CompletedAt??"")==(completedAt??""))return true;
        DateTimeOffset left,right;
        return TryReminderTime(current.CompletedAt,out left) && TryReminderTime(completedAt,out right) && left==right;
    }
    static bool SameOutstandingItem(PendingItem a,PendingItem b){return SameProgressEditorContent(a.Html,b.Html) && SameProgressEditorContent(a.NoteHtml,b.NoteHtml) && a.Priority==b.Priority && a.Completion==b.Completion && SameOutstandingState(a,b.Done,b.CompletedAt) && SameOutstandingReminder(a,b);}
    static bool SameOutstandingReminder(PendingItem a,PendingItem b) {
        return FloatingReminderRepeatRule.Same(a.RepeatRule,b.RepeatRule) && (a.ReminderAt==b.ReminderAt || SameReminderValue(a.ReminderAt,b.ReminderAt));
    }
    static bool SameOutstandingList(List<PendingItem> a,List<PendingItem> b) {
        return a!=null && a.Count==b.Count && a.Zip(b,(left,right)=>left.Id==right.Id && SameOutstandingItem(left,right)).All(same=>same);
    }
    // Compare only the submitted change. Other writers may have updated a
    // sibling, a reminder or the completion state before the response arrived.
    static bool OutstandingWriteConfirmed(SharedList before,List<PendingItem> sent,SharedList current) {
        if(current.CommentId<=0)return false;
        if(SameOutstandingList(sent,current.Items))return true;
        var prior=before.Items.ToDictionary(row=>row.Id);
        var latest=current.Items.ToDictionary(row=>row.Id);
        foreach(var row in sent) {
            PendingItem original,actual;
            if(!prior.TryGetValue(row.Id,out original)) {
                if(!latest.TryGetValue(row.Id,out actual))return false;
                // A new item's default state and absent reminder were not edits.
                var expected=row.Copy();
                if(!row.Done && String.IsNullOrEmpty(row.CompletedAt)) {
                    expected.Done=actual.Done;
                    expected.CompletedAt=actual.CompletedAt;
                }
                if(row.Completion==0)expected.Completion=actual.Completion;
                if(String.IsNullOrEmpty(row.ReminderAt) && String.IsNullOrEmpty(row.RepeatRule)) {
                    expected.ReminderAt=actual.ReminderAt;
                    expected.RepeatRule=actual.RepeatRule;
                }
                if(!SameOutstandingItem(expected,actual))return false;
                continue;
            }
            prior.Remove(row.Id);
            if(SameOutstandingItem(original,row))continue;
            if(!latest.TryGetValue(row.Id,out actual))return false;
            if(!SameProgressEditorContent(original.Html,row.Html) && !SameProgressEditorContent(row.Html,actual.Html))return false;
            if(!SameProgressEditorContent(original.NoteHtml,row.NoteHtml) && !SameProgressEditorContent(row.NoteHtml,actual.NoteHtml))return false;
            if(original.Priority!=row.Priority && actual.Priority!=row.Priority)return false;
            if(original.Completion!=row.Completion && actual.Completion!=row.Completion)return false;
            if(!SameOutstandingState(original,row.Done,row.CompletedAt) && !SameOutstandingState(actual,row.Done,row.CompletedAt))return false;
            if(!SameOutstandingReminder(original,row) && !SameOutstandingReminder(actual,row))return false;
        }
        return !prior.Keys.Any(latest.ContainsKey);
    }
    static T MergeOutstandingField<T>(T original,T proposed,T latest){if(EqualityComparer<T>.Default.Equals(original,proposed))return latest;if(!EqualityComparer<T>.Default.Equals(original,latest) && !EqualityComparer<T>.Default.Equals(proposed,latest))throw new Exception("这条遗留事项的同一内容已在其他窗口修改，当前输入已保留，请重新读取后合并。");return proposed;}
    // Titles and their gallery are stored together. Only split off a run of
    // trailing images: an embedded picture may be anchored to a specific word.
    static readonly Regex OutstandingGalleryTag=new Regex("<p"+EditorTagEnd+@"\s*(?:"+EditorImagePattern+@"\s*)+</p\s*>|"+EditorImagePattern,RegexOptions.IgnoreCase);
    static bool SplitOutstandingGallery(string html,out string text,out string gallery) {
        int offset=html.Length;
        var images=OutstandingGalleryTag.Matches(html);
        for(int i=images.Count-1;i>=0;i--) {
            var image=images[i];
            if(!ProgressLayoutSpace(html,image.Index+image.Length,offset))break;
            offset=image.Index;
        }
        text=html.Substring(0,offset);
        gallery=html.Substring(offset);
        return text.Length>0 && !Regex.IsMatch(text,@"<img\b",RegexOptions.IgnoreCase);
    }
    static string MergeOutstandingParts(string original,string proposed,string latest) {
        string oldText,oldImages,newText,newImages,currentText,currentImages;
        if(!SplitOutstandingGallery(original,out oldText,out oldImages) ||
           !SplitOutstandingGallery(proposed,out newText,out newImages) ||
           !SplitOutstandingGallery(latest,out currentText,out currentImages))return null;
        // A retry can see its own text already merged with the other writer's
        // picture (or vice versa) after the original response went missing.
        string text=MergeOutstandingPart(oldText,newText,currentText);
        string images=MergeOutstandingPart(oldImages,newImages,currentImages);
        return text==null || images==null?null:text+images;
    }
    static string MergeOutstandingPart(string original,string proposed,string latest) {
        if(SameProgressEditorContent(original,proposed) || SameProgressEditorContent(proposed,latest))return latest;
        return SameProgressEditorContent(original,latest)?proposed:null;
    }
    // Match content rather than the browser's attribute case or preview bytes.
    static string OutstandingBlockKey(string block) {
        return EditorContentLayout(block)+String.Concat(ProgressEditorImageKeys(block).Select(key=>key.Length+":"+key));
    }
    // Each original paragraph occupies an odd slot. Even slots hold insertions
    // between them. An edit changing the size of a replacement is ambiguous.
    static bool OutstandingBlock(string block) {
        return CompleteProgressParagraph(block) || Regex.IsMatch(block,@"^<img\b",RegexOptions.IgnoreCase);
    }
    static string[] AlignOutstandingParagraphs(List<string> original,List<string> blocks,Dictionary<string,int> positions,bool softLines=false) {
        if(blocks==null || blocks.Count==0 || !blocks.All(OutstandingBlock))return null;
        var keys=blocks.Select(OutstandingBlockKey).ToList();
        if(keys.Distinct().Count()!=keys.Count)return null;
        var counts=new int[2*original.Count+1];
        for(int i=1;i<counts.Length;i+=2)counts[i]=1;
        var edits=new List<ProgressEdit>();
        SplitProgressEdits(original,keys,0,edits);
        if(softLines && original.Count==1 && keys.Count>=3) {
            int anchor=keys.IndexOf(original[0]);
            if(anchor>0 && anchor+1<keys.Count && AnchorProgressParagraph(blocks[anchor])) {
                counts[0]=anchor;
                counts[2]=keys.Count-anchor-1;
                edits.Clear();
            }
        }
        foreach(var edit in edits) {
            if(edit.Start==edit.End)counts[2*edit.Start]=edit.Length;
            else if(edit.Length==0)for(int j=edit.Start;j<edit.End;j++)counts[2*j+1]=0;
            else if(edit.End-edit.Start!=edit.Length)return null;
        }
        var result=new string[counts.Length];
        int offset=0;
        for(int i=0;i<counts.Length;i++) {
            result[i]=counts[i]==0?"":counts[i]==1?blocks[offset]:String.Concat(blocks.GetRange(offset,counts[i]));
            for(int j=0;j<counts[i];j++,offset++) {
                int slot;
                if(positions.TryGetValue(keys[offset],out slot) && slot!=i)return null;
                positions[keys[offset]]=i;
            }
        }
        return result;
    }
    static string JoinOutstandingInsertions(string left,string right,bool keepOrder=false) {
        var a=ProgressBlocks(left).Select(OutstandingBlockKey).ToList();
        var b=ProgressBlocks(right).Select(OutstandingBlockKey).ToList();
        // A retry may already contain the other writer's entire run. Keep its
        // position, but do not infer the order of partially overlapping edits.
        int at=b.IndexOf(a[0]);
        if(at>=0 && b.Skip(at).Take(a.Count).SequenceEqual(a))return right;
        at=a.IndexOf(b[0]);
        if(at>=0 && a.Skip(at).Take(b.Count).SequenceEqual(b))return left;
        if(a.Intersect(b).Any())return null;
        return keepOrder || String.CompareOrdinal(a[0],b[0])<0?left+right:right+left;
    }
    static string MergeOutstandingParagraphs(string original,string proposed,string latest) {
        var source=ProgressBlocks(original);
        if(source==null || source.Count==0 || !source.All(OutstandingBlock))return null;
        var keys=source.Select(OutstandingBlockKey).ToList();
        var positions=new Dictionary<string,int>(StringComparer.Ordinal);
        for(int i=0;i<keys.Count;i++)positions[keys[i]]=2*i+1;
        if(positions.Count!=keys.Count)return null;
        var mine=AlignOutstandingParagraphs(keys,ProgressBlocks(proposed),positions);
        var theirs=AlignOutstandingParagraphs(keys,ProgressBlocks(latest),positions);
        if(mine==null || theirs==null)return null;
        for(int i=0;i<mine.Length;i++) {
            bool inserted=i%2==0;
            string before=inserted?"":source[i/2],left=mine[i],right=theirs[i];
            string value=MergeOutstandingPart(before,left,right);
            if(value==null) {
                if(inserted)value=JoinOutstandingInsertions(left,right);
                else if(Regex.IsMatch(left,@"<img\b",RegexOptions.IgnoreCase)!=Regex.IsMatch(right,@"<img\b",RegexOptions.IgnoreCase))
                    value=MergeProgressEdgeImages(before,new List<List<string>>{new List<string>{left},new List<string>{right}});
                if(value==null && !inserted && left!="" && right!="")
                    value=MergeIndependentLines(before,new List<List<string>>{new List<string>{right},new List<string>{left}},true);
                if(value==null)return null;
            }
            mine[i]=value;
        }
        string merged=String.Concat(mine);
        return merged.Length==0?null:merged;
    }
    static string MergeOutstandingHtml(string original,string proposed,string latest) {
        if(SameProgressEditorContent(original,proposed) || SameProgressEditorContent(proposed,latest))return latest;
        if(SameProgressEditorContent(original,latest))return proposed;
        string merged=null;
        if(HasOutstandingNote(proposed) && HasOutstandingNote(latest))
            merged=MergeOutstandingParagraphs(original??"",proposed,latest) ?? MergeOutstandingParts(original??"",proposed,latest);
        if(!HasOutstandingNote(merged))throw new Exception("这条遗留事项的正文或备注已在其他窗口修改，当前输入已保留，请重新读取后合并。");
        return merged;
    }
    static void CheckOutstandingDeletion(PendingItem opened,PendingItem latest) {
        if(opened==null || opened.Id!=latest.Id || !SameOutstandingItem(opened,latest))
            throw new Exception("待删除的遗留事项已在其他窗口修改，请重新读取后再删除。");
    }

    // A cache contains an editor snapshot, not a request to replace every
    // field. Bring untouched fields up to date before calculating dirty flags.
    static bool RebaseOutstandingDraft(OutstandingDraftCache draft,PendingItem latest,string latestEditorNote,string appearance) {
        if(latest==null)return true;
        var before=draft.Original;
        if(before==null || before.Id!=latest.Id)return false;
        bool safe=true;
        string latestText=OutstandingEditorText(latest.Html);
        if(draft.Text==OutstandingEditorText(before.Html))draft.Text=latestText;
        else if(draft.Text!=latestText && OutstandingEditorText(before.Html)!=latestText)safe=false;
        if(!draft.NoteChanged)draft.NoteHtml=latestEditorNote;
        else if(!SameOutstandingNoteEditorContent(draft.NoteHtml,latestEditorNote) &&
                !SameProgressEditorContent(before.NoteHtml,latest.NoteHtml))safe=false;
        if(draft.Priority==before.Priority)draft.Priority=latest.Priority;
        else if(draft.Priority!=latest.Priority && latest.Priority!=before.Priority)safe=false;
        if(draft.Appearance==draft.OriginalAppearance)draft.Appearance=appearance;
        else if(draft.Appearance!=appearance && draft.OriginalAppearance!=appearance)safe=false;
        if(draft.RemoveExistingImages) {
            var images=ProgressEditorImageKeys(latest.Html);
            if(images.Count==0)draft.RemoveExistingImages=false;
            else if(!images.SequenceEqual(ProgressEditorImageKeys(before.Html),StringComparer.Ordinal))safe=false;
        }
        return safe;
    }
    // Each editor submits only its delta; an older window must not replace another window's saved list.
    static List<PendingItem> MergeOutstandingEdits(List<PendingItem> original,List<PendingItem> proposed,List<PendingItem> latest) {
        var result=latest.Select(item=>item.Copy()).ToList();
        foreach(var before in original) {
            var desired=proposed.FirstOrDefault(item=>item.Id==before.Id);var current=result.FirstOrDefault(item=>item.Id==before.Id);
            if(desired==null){if(current!=null){CheckOutstandingDeletion(before,current);result.Remove(current);}continue;}
            if(current==null){if(!SameOutstandingItem(before,desired))throw new Exception("这条遗留事项已被删除或移动，当前输入已保留。");continue;}
            current.Html=MergeOutstandingHtml(before.Html,desired.Html,current.Html);current.NoteHtml=MergeOutstandingHtml(before.NoteHtml,desired.NoteHtml,current.NoteHtml);
            current.Priority=MergeOutstandingField(before.Priority,desired.Priority,current.Priority);
            current.Completion=MergeOutstandingField(before.Completion,desired.Completion,current.Completion);
            // Completion and its timestamp describe one transition. Concurrent
            // clicks to the same state keep the first saved timestamp.
            if(before.Done!=desired.Done) {
                if(current.Done!=desired.Done) {
                    if(!SameOutstandingState(current,before.Done,before.CompletedAt))throw new Exception(OutstandingStateConflict);
                    current.Done=desired.Done;
                    current.CompletedAt=desired.CompletedAt;
                }
            } else if(current.Done==before.Done) {
                current.CompletedAt=MergeOutstandingField(before.CompletedAt,desired.CompletedAt,current.CompletedAt);
            }
            // The next occurrence and its recurrence form one scheduling choice.
            if(!SameOutstandingReminder(before,desired) && !SameOutstandingReminder(current,desired)) {
                if(!SameOutstandingReminder(current,before))throw new Exception("这条遗留事项的提醒已在其他窗口修改，请重新读取后再设置。");
                current.ReminderAt=desired.ReminderAt;
                current.RepeatRule=desired.RepeatRule;
            }
        }
        foreach(var added in proposed.Where(item=>!original.Any(before=>before.Id==item.Id))) {
            var current=result.FirstOrDefault(item=>item.Id==added.Id);
            if(current==null)result.Add(added.Copy());else if(!SameOutstandingItem(added,current))throw new Exception("同一遗留事项已在其他窗口保存，当前输入已保留，请重新读取后合并。");
        }
        return result;
    }
}

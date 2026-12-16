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
    static bool SameOutstandingItem(PendingItem a,PendingItem b){return SameProgressEditorContent(a.Html,b.Html) && SameProgressEditorContent(a.NoteHtml,b.NoteHtml) && a.Priority==b.Priority && a.Completion==b.Completion && a.Done==b.Done && a.CompletedAt==b.CompletedAt && a.ReminderAt==b.ReminderAt && a.RepeatRule==b.RepeatRule;}
    static T MergeOutstandingField<T>(T original,T proposed,T latest){if(EqualityComparer<T>.Default.Equals(original,proposed))return latest;if(!EqualityComparer<T>.Default.Equals(original,latest) && !EqualityComparer<T>.Default.Equals(proposed,latest))throw new Exception("这条遗留事项的同一内容已在其他窗口修改，当前输入已保留，请重新读取后合并。");return proposed;}
    // Titles and their gallery are stored together. Only split off a run of
    // trailing images: an embedded picture may be anchored to a specific word.
    static readonly Regex OutstandingGalleryTag=new Regex(@"<p(?:\s[^>]*)?>\s*(?:<img\b[^>]*>\s*)+</p\s*>|<img\b[^>]*>",RegexOptions.IgnoreCase);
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
    // Only combine edits at unambiguous positions. Reordering, duplicate
    // paragraphs or two competing replacements still need a user decision.
    static string MergeOutstandingParagraphs(string original,string proposed,string latest) {
        var source=ProgressBlocks(original);
        if(source==null || source.Count==0 || !source.All(CompleteProgressParagraph))return null;
        var mine=ProgressBlocks(proposed);
        var theirs=ProgressBlocks(latest);
        if(mine==null || theirs==null || source.Count!=mine.Count || mine.Count!=theirs.Count ||
            !mine.All(CompleteProgressParagraph) || !theirs.All(CompleteProgressParagraph))return null;
        var positions=UniqueProgressBlocks(source,0,source.Count);
        if(positions.Count!=source.Count || mine.Distinct().Count()!=mine.Count || theirs.Distinct().Count()!=theirs.Count)return null;
        var merged=new List<string>(source.Count);
        for(int i=0;i<source.Count;i++) {
            string before=source[i],left=mine[i],right=theirs[i];
            int pos;
            if((positions.TryGetValue(left,out pos) && pos!=i) || (positions.TryGetValue(right,out pos) && pos!=i))return null;
            if(SameProgressEditorContent(before,left) || SameProgressEditorContent(left,right))merged.Add(right);
            else if(SameProgressEditorContent(before,right))merged.Add(left);
            else {
                if(Regex.IsMatch(left,@"<img\b",RegexOptions.IgnoreCase) == Regex.IsMatch(right,@"<img\b",RegexOptions.IgnoreCase))return null;
                string block=MergeProgressEdgeImages(before,new List<List<string>>{new List<string>{left},new List<string>{right}});
                if(block==null)return null;
                merged.Add(block);
            }
        }
        return String.Concat(merged);
    }
    static string MergeOutstandingHtml(string original,string proposed,string latest) {
        if(SameProgressEditorContent(original,proposed) || SameProgressEditorContent(proposed,latest))return latest;
        if(SameProgressEditorContent(original,latest))return proposed;
        string merged=MergeOutstandingParts(original??"",proposed??"",latest??"") ??
            MergeOutstandingParagraphs(original??"",proposed??"",latest??"");
        if(merged==null)throw new Exception("这条遗留事项的正文或备注已在其他窗口修改，当前输入已保留，请重新读取后合并。");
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
                    current.Done=desired.Done;
                    current.CompletedAt=desired.CompletedAt;
                }
            } else if(current.Done==before.Done) {
                current.CompletedAt=MergeOutstandingField(before.CompletedAt,desired.CompletedAt,current.CompletedAt);
            }
            current.ReminderAt=MergeOutstandingField(before.ReminderAt,desired.ReminderAt,current.ReminderAt);
            current.RepeatRule=MergeOutstandingField(before.RepeatRule,desired.RepeatRule,current.RepeatRule);
        }
        foreach(var added in proposed.Where(item=>!original.Any(before=>before.Id==item.Id))) {
            var current=result.FirstOrDefault(item=>item.Id==added.Id);
            if(current==null)result.Add(added.Copy());else if(!SameOutstandingItem(added,current))throw new Exception("同一遗留事项已在其他窗口保存，当前输入已保留，请重新读取后合并。");
        }
        return result;
    }
}

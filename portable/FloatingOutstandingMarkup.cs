// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Collections.Generic;
using System.Linq;
using System.Net;
using System.Text;
using System.Text.RegularExpressions;

internal sealed partial class FloatingWindow {
    static string OutstandingAttribute(string tag,string name) {
        // Consume each complete attribute, including its quoted value. Marker-like
        // text inside title/alt must not be interpreted as a second attribute.
        foreach(Match attribute in Regex.Matches(tag??"", @"(?:\s)(?<name>[^\s=/>]+)(?:\s*=\s*(?:""(?<double>[^""]*)""|'(?<single>[^']*)'|(?<bare>[^\s>]+)))?",RegexOptions.Singleline)) {
            if(!String.Equals(attribute.Groups["name"].Value,name,StringComparison.OrdinalIgnoreCase))continue;
            return WebUtility.HtmlDecode(attribute.Groups["double"].Success?attribute.Groups["double"].Value:
                attribute.Groups["single"].Success?attribute.Groups["single"].Value:attribute.Groups["bare"].Value);
        }
        return null;
    }
    enum OutstandingCommentKind { Other, Shared, Activity }
    static OutstandingCommentKind ClassifyOutstandingComment(string html) {
        html=html??"";
        bool beforeList=true;
        foreach(Match token in ProgressTags.Matches(html)) {
            string tag=token.Value;
            if(!Regex.IsMatch(tag,@"^<[a-z]",RegexOptions.IgnoreCase))continue;
            string type=OutstandingAttribute(tag,"data-tasktrace-comment-type");
            if(String.Equals(type,"outstanding",StringComparison.OrdinalIgnoreCase))return OutstandingCommentKind.Shared;
            // A historical snapshot may quote a whole list inside a wrapper.
            // After a heading or row, pasted activity belongs to that list.
            if(beforeList && (String.Equals(type,"item-activity",StringComparison.OrdinalIgnoreCase) ||
                OutstandingAttribute(tag,"data-tasktrace-review-change")!=null))return OutstandingCommentKind.Activity;
            if(Regex.IsMatch(tag,@"^<(?:h3|li)(?=[\s/>])",RegexOptions.IgnoreCase))beforeList=false;
            if(Regex.IsMatch(tag,@"^<aside\b",RegexOptions.IgnoreCase) &&
                OutstandingAttribute(tag,"data-tasktrace-outstanding-note")!=null)return OutstandingCommentKind.Shared;
        }
        // A mention in a normal comment must never replace the actual shared list.
        bool headingMatches=ProgressElementRanges(html,"h3").Any(heading=>
            WebUtility.HtmlDecode(ProgressTags.Replace(html.Substring(heading.InnerStart,heading.InnerEnd-heading.InnerStart),"")).Trim()==SharedHeading);
        return headingMatches?OutstandingCommentKind.Shared:OutstandingCommentKind.Other;
    }
    static bool IsSharedComment(string html) {return ClassifyOutstandingComment(html)==OutstandingCommentKind.Shared;}

    // State spans must be direct children. A memo may be wrapped in a div
    // but a nested bullet owns its own memo.
    // Keep the original bytes around those ranges, including nested lists and images.
    static IEnumerable<HtmlRange> SharedItemMetadata(string body) {
        var stack=new List<string>();
        HtmlRange current=null;int level=0;
        foreach(Match token in ProgressTags.Matches(body)) {
            var tag=Regex.Match(token.Value,@"^<(/?)([a-z][a-z0-9:_-]*)(?=[\s/>])",RegexOptions.IgnoreCase);
            if(!tag.Success)continue;
            string name=tag.Groups[2].Value.ToLowerInvariant();
            if(tag.Groups[1].Value=="/") {
                int open=stack.LastIndexOf(name);
                if(open<0)continue;
                // A nested list may omit its final </li>.
                stack.RemoveRange(open,stack.Count-open);
            } else {
                if(current==null && ((name=="span" && stack.Count==0 && OutstandingAttribute(token.Value,"data-tasktrace-outstanding-state")=="true") ||
                    (name=="aside" && !stack.Contains("li") && OutstandingAttribute(token.Value,"data-tasktrace-outstanding-note")!=null))) {
                    level=stack.Count;
                    current=new HtmlRange{Start=token.Index,InnerStart=token.Index+token.Length,Tag=token.Value};
                }
                if(!token.Value.EndsWith("/>") && !Regex.IsMatch(name,@"^(?:area|base|br|col|embed|hr|img|input|link|meta|param|source|track|wbr)$"))
                    stack.Add(name);
            }
            if(current==null || stack.Count>level)continue;
            if(stack.Count<level){current=null;continue;}
            current.InnerEnd=Math.Max(current.InnerStart,token.Index);
            current.End=token.Index+token.Length;
            yield return current;
            current=null;
        }
    }

    static PendingItem ReadSharedItem(string id,int priority,string tag,string body) {
        string legacy=null;
        var text=new StringBuilder();var note=new StringBuilder();int cursor=0;
        foreach(var part in SharedItemMetadata(body)) {
            text.Append(body,cursor,part.Start-cursor);
            if(part.Tag.StartsWith("<span",StringComparison.OrdinalIgnoreCase))legacy=part.Tag;
            else note.Append(body,part.InnerStart,part.InnerEnd-part.InnerStart);
            cursor=part.End;
        }
        text.Append(body,cursor,body.Length-cursor);
        // Older peers copied only the inner HTML. The last state span supplies
        // missing groups, but an explicit reopen, zero or cleared alarm wins.
        string done=OutstandingAttribute(tag,"data-done"),completed=OutstandingAttribute(tag,"data-completed-at");
        if(done==null) {
            done=OutstandingAttribute(legacy,"data-done");
            if(completed==null)completed=OutstandingAttribute(legacy,"data-completed-at");
        }
        bool finished=String.Equals(done,"true",StringComparison.OrdinalIgnoreCase);
        string reminder=OutstandingAttribute(tag,"data-reminder"),repeat=OutstandingAttribute(tag,"data-reminder-repeat");
        if(reminder==null && repeat==null) {
            reminder=OutstandingAttribute(legacy,"data-reminder");
            repeat=OutstandingAttribute(legacy,"data-reminder-repeat");
        }
        return new PendingItem{Id=id,Html=text.ToString(),NoteHtml=note.ToString(),Priority=Math.Max(0,Math.Min(9,priority)),
            Done=finished,CompletedAt=finished?completed:null,ReminderAt=reminder,RepeatRule=repeat,
            Completion=ManualCompletion(OutstandingAttribute(tag,"data-progress")??OutstandingAttribute(legacy,"data-progress"))};
    }

    static List<SharedItemMarkup> SharedListItems(string html,HtmlRange list) {
        var items=new List<SharedItemMarkup>();
        string body=html.Substring(list.InnerStart,list.InnerEnd-list.InnerStart);
        int nestedLists=0,bodyStart=-1;string attrs=null;
        foreach(Match token in ProgressTags.Matches(body)) {
            var tag=Regex.Match(token.Value,@"^<(/?)(ul|ol|li)\b",RegexOptions.IgnoreCase);
            if(!tag.Success)continue;
            bool closing=tag.Groups[1].Value=="/";string name=tag.Groups[2].Value.ToLowerInvariant();
            if(name!="li"){nestedLists+=closing?-1:1;continue;}
            if(nestedLists!=0)continue;
            // HTML permits </li> to be omitted before the next sibling or </ul>.
            if(bodyStart>=0)items.Add(new SharedItemMarkup{Attrs=attrs,Body=body.Substring(bodyStart,token.Index-bodyStart)});
            bodyStart=closing?-1:token.Index+token.Length;
            attrs=closing?null:token.Value.Substring(3,token.Value.Length-4);
        }
        if(bodyStart>=0)items.Add(new SharedItemMarkup{Attrs=attrs,Body=body.Substring(bodyStart)});
        return items;
    }

    static IEnumerable<SharedItemMarkup> SharedItemMarkups(string html) {
        html=html??"";
        var lists=ProgressElementRanges(html,"ul");
        var headings=ProgressElementRanges(html,"h3");
        // Same list selection as the web reader: h3 + ul, then an explicit ID list.
        // Restrict to direct items so bullets in descriptions/memos do not become tasks.
        var selected=lists.FirstOrDefault(list=>headings.Any(heading=>heading.End<=list.Start &&
            !ProgressTags.Matches(html.Substring(heading.End,list.Start-heading.End)).Cast<Match>().Any(token=>!token.Value.StartsWith("<!--",StringComparison.Ordinal))));
        if(selected==null)selected=lists.FirstOrDefault(list=>SharedListItems(html,list).Any(item=>
            OutstandingAttribute("<li "+item.Attrs+">","data-id")!=null));
        if(selected==null)return new SharedItemMarkup[0];
        // A nested memo may have its own heading or the first named bullet.
        var outer=lists.First(list=>list.Start<=selected.Start && list.End>=selected.End);
        return SharedListItems(html,outer);
    }
}

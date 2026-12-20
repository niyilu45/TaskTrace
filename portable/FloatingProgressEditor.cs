// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Collections;
using System.Collections.Generic;
using System.Linq;
using System.Net;
using System.Net.Http;
using System.Text;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Text.RegularExpressions;
using System.Runtime.InteropServices;
using System.Windows.Forms;

// Task names have their own saved baseline; editing a name must not create progress.
internal sealed class TaskNameEditor : UserControl {
    internal readonly TextBox Input = new TextBox {Dock=DockStyle.Fill,MaxLength=250,AccessibleName="任务名",AccessibleDescription="修改任务名后点击保存任务名"};
    internal readonly Button SaveButton = new Button {Text="保存任务名",Dock=DockStyle.Fill,AccessibleName="保存任务名"};
    readonly Func<string,string,Task<string>> write;
    readonly Action<string> feedback;
    internal Func<bool> CanSave;
    internal string SavedTitle {get;private set;}
    internal bool Saving {get;private set;}
    internal bool Dirty {get{return !String.Equals(Input.Text.Trim(),SavedTitle.Trim(),StringComparison.Ordinal);}}
    internal event EventHandler Saved;
    internal TaskNameEditor(string title,Func<string,string,Task<string>> write,Action<string> feedback) {
        this.write=write;this.feedback=feedback;SavedTitle=title??"";
        Dock=DockStyle.Fill;Margin=Padding.Empty;Padding=new Padding(14,8,14,0);
        var row=new TableLayoutPanel{Dock=DockStyle.Fill,ColumnCount=2,RowCount=2,Margin=Padding.Empty};
        row.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,100));row.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute,112));
        row.RowStyles.Add(new RowStyle(SizeType.Absolute,20));row.RowStyles.Add(new RowStyle(SizeType.Percent,100));
        var label=new Label{Text="任务名",Dock=DockStyle.Fill,TextAlign=System.Drawing.ContentAlignment.MiddleLeft,AccessibleName="任务名说明"};
        row.Controls.Add(label,0,0);row.SetColumnSpan(label,2);row.Controls.Add(Input,0,1);row.Controls.Add(SaveButton,1,1);Controls.Add(row);
        Input.Text=SavedTitle;SaveButton.Enabled=false;
        Input.TextChanged+=delegate{SaveButton.Enabled=!Saving && Dirty;};
        Input.KeyDown+=delegate(object sender,KeyEventArgs e){if(e.KeyCode==Keys.Enter){e.SuppressKeyPress=true;SaveButton.PerformClick();}};
        SaveButton.Click+=async delegate{await Save();};
    }
    internal void Discard() {if(Saving)return;Input.Text=SavedTitle;SaveButton.Enabled=false;}
    internal async Task<bool> Save() {
        if(Saving)return false;
        if(!Dirty)return true;
        string title=Input.Text.Trim();
        if(title.Length==0){feedback("任务名不能为空，请填写后再保存。");Input.Focus();return false;}
        if(CanSave!=null && !CanSave()){feedback("正在保存其他内容，请稍后再保存任务名。");return false;}
        Saving=true;Input.ReadOnly=true;SaveButton.Enabled=false;
        try {
            SavedTitle=await write(SavedTitle,title);Input.Text=SavedTitle;
            feedback("任务名已保存。");var handler=Saved;if(handler!=null)handler(this,EventArgs.Empty);
            return true;
        } catch(Exception error){feedback("任务名未保存："+error.Message);return false;}
        finally{Saving=false;if(!IsDisposed){Input.ReadOnly=false;SaveButton.Enabled=Dirty;}}
    }
}

[ComVisible(true)]
public sealed class ProgressHtmlEditorBridge {
    internal Action<string,string,int> ImageDoubleClicked;
    internal Action Pasted;
    public void NotifyPaste(){var callback=Pasted;if(callback!=null)callback();}
    internal Func<string> ReadClipboardHtml;
    internal Action<string> ClipboardError;
    internal Func<Task<string>> ReadClipboardHtmlAsync;
    internal Action<int,string> PasteCompleted;
    public bool UsesAsyncClipboard(){return ReadClipboardHtmlAsync!=null;}
    bool disconnected;
    internal void Disconnect(){disconnected=true;Pasted=null;ClipboardError=null;PasteCompleted=null;ImageDoubleClicked=null;ReadClipboardHtml=null;ReadClipboardHtmlAsync=null;WriteClipboardHtml=null;}
    public async void RequestPasteHtml(int id){await CompletePasteAsync(id);}
    internal async Task CompletePasteAsync(int id) {
        if(disconnected)return;
        string html="";
        try {var read=ReadClipboardHtmlAsync;if(read!=null)html=await read();}
        catch(Exception error){if(!disconnected)ReportClipboardError(error.Message);}
        if(disconnected)return;
        try {var complete=PasteCompleted;if(complete!=null)complete(id,html);}
        catch(Exception error){ReportClipboardError("粘贴未完成，原有内容已保留："+error.Message);FloatingRuntimeErrors.Report(error,"图片粘贴回调");}
    }
    void ReportClipboardError(string message){try{var report=ClipboardError;if(report!=null)report(message);}catch(Exception error){FloatingRuntimeErrors.Report(error,"剪贴板错误提示");}}
    public string PasteHtml(){try{return ReadClipboardHtml();}catch(Exception error){if(ClipboardError!=null)ClipboardError(error.Message);return "";}}
    internal Func<string,string,bool> WriteClipboardHtml;
    public bool CopyHtml(string html,string text){try{if(WriteClipboardHtml!=null && WriteClipboardHtml(html,text))return true;if(ClipboardError!=null)ClipboardError("复制失败，剪贴板可能被其他程序占用，请重试。");}catch(Exception error){if(ClipboardError!=null)ClipboardError("复制失败："+error.Message);}return false;}
    public void OpenImage(string source,string retainedSource,int view) {
        var callback=ImageDoubleClicked;if(callback!=null)callback(source??"",retainedSource??"",view);
    }
}

internal sealed class ProgressClipboardErrorEventArgs : EventArgs {public readonly string Message;public ProgressClipboardErrorEventArgs(string message){Message=message;}}

internal sealed class ProgressEditorImageEventArgs : EventArgs {
    public readonly string Source,RetainedSource;
    readonly Action<bool> restore;
    public ProgressEditorImageEventArgs(string source,string retainedSource,Action<bool> restoreView=null) {Source=source??"";RetainedSource=retainedSource??"";restore=restoreView;}
    internal void RestoreEditorView(bool finished=false){if(restore!=null)restore(finished);}
}

internal sealed class ProgressEditorBrowser : WebBrowser {
    internal Func<Keys,bool> ClipboardShortcut;
    protected override bool ProcessCmdKey(ref Message message,Keys keyData) {
        return (ClipboardShortcut!=null && ClipboardShortcut(keyData)) || base.ProcessCmdKey(ref message,keyData);
    }
    static bool IsEditorTab(Keys keyData){return keyData==Keys.Tab || keyData==(Keys.Shift|Keys.Tab);}
    public override bool PreProcessMessage(ref Message message) {
        // Consume Tab before the ActiveX accelerator/focus hand-off. It must
        // never loop back through the enclosing UserControl's tab navigation.
        if(message.Msg==0x100) {
            var keys=(Keys)message.WParam.ToInt32()|ModifierKeys;
            if(IsEditorTab(keys) && ClipboardShortcut!=null && ClipboardShortcut(keys))return true;
        }
        return base.PreProcessMessage(ref message);
    }
    protected override bool ProcessDialogKey(Keys keyData) {
        if(IsEditorTab(keyData) && ClipboardShortcut!=null && ClipboardShortcut(keyData))return true;
        return base.ProcessDialogKey(keyData);
    }
    internal bool ShortcutForTest(Keys keyData){var message=new Message();return ProcessCmdKey(ref message,keyData);}
}

internal sealed class ProgressHtmlEditor : UserControl {
    readonly ProgressEditorBrowser browser = new ProgressEditorBrowser { Dock = DockStyle.Fill, AllowWebBrowserDrop = false, IsWebBrowserContextMenuEnabled = false, WebBrowserShortcutsEnabled = true, ScriptErrorsSuppressed = true };
    readonly ContextMenuStrip clipboardMenu=new ContextMenuStrip();
    readonly ToolStripSeparator imageCopySeparator=new ToolStripSeparator();
    readonly ToolStripMenuItem copyImageMenu=new ToolStripMenuItem("复制图片");
    readonly ToolStripMenuItem copyTextMenu=new ToolStripMenuItem("复制");
    readonly ToolStripMenuItem cutTextMenu=new ToolStripMenuItem("剪切");
    readonly ToolStripMenuItem pasteTextMenu=new ToolStripMenuItem("粘贴");
    string contextImageHtml="";
    readonly ProgressHtmlEditorBridge bridge = new ProgressHtmlEditorBridge();
    string pendingHtml = "";
    string observedHtml = "";
    int changeVersion;
    int imageDoubleClickCount;
    bool ready, changing, readOnly, notifying;
    readonly Timer changeTimer=new Timer{Interval=35};
    public event EventHandler HtmlChanged;
    internal event EventHandler ContentReplaced;
    internal event EventHandler ReadOnlyChanged;
    internal Action FlushLinkedChanges;
    internal Func<bool> LinkedPastePending;
    internal bool IsReadOnly { get { return readOnly; } }
    internal event EventHandler<ProgressClipboardErrorEventArgs> ClipboardFailed;
    public event EventHandler<ProgressEditorImageEventArgs> ImageDoubleClicked;

    public ProgressHtmlEditor():this(FloatingClipboard.HtmlAsync,true) {}
    internal ProgressHtmlEditor(Func<Task<string>> readClipboardHtmlAsync,bool asyncClipboard):this(new Func<string>(()=>"")){bridge.ReadClipboardHtmlAsync=asyncClipboard?readClipboardHtmlAsync:null;}
    internal ProgressHtmlEditor(Func<string> readClipboardHtml):this(readClipboardHtml,FloatingClipboard.Copy) {}
    internal ProgressHtmlEditor(Func<string> readClipboardHtml,Func<string,string,bool> writeClipboardHtml) {
        bridge.ReadClipboardHtml=readClipboardHtml;bridge.WriteClipboardHtml=writeClipboardHtml;
        bridge.PasteCompleted=delegate(int id,string html) {
            if(IsDisposed || Disposing || !IsHandleCreated)return;
            FloatingUi.Post(this,new Action(delegate {
                if(IsDisposed || !ready || browser.Document==null)return;
                browser.Document.InvokeScript("completeTaskTracePaste",new object[]{id,html});
                // Send the inserted content to a linked editor before the waiting
                // save can lock either document or a focus event can replace it.
                NotifyChanged();
            }));
        };
        bridge.ClipboardError=delegate(string message){if(!IsDisposed && !Disposing && IsHandleCreated)FloatingUi.Post(this,new Action(delegate{var handler=ClipboardFailed;if(!IsDisposed && handler!=null)handler(this,new ProgressClipboardErrorEventArgs(message));}));};
        bridge.ImageDoubleClicked=QueueImageDoubleClick;bridge.Pasted=delegate{if(!IsDisposed && !Disposing && IsHandleCreated)FloatingUi.Post(this,new Action(QueueChanged));};browser.ObjectForScripting=bridge;
        browser.ClipboardShortcut=HandleClipboardShortcut;
        Controls.Add(browser);
        clipboardMenu.Items.AddRange(new ToolStripItem[]{copyImageMenu,imageCopySeparator,copyTextMenu,cutTextMenu,pasteTextMenu});
        clipboardMenu.Items.Add("全选",null,delegate{browser.Document.InvokeScript("selectAllTaskTrace");});
        copyImageMenu.Click+=delegate{if(contextImageHtml!="")bridge.CopyHtml(contextImageHtml,"");};
        copyTextMenu.Click+=delegate{browser.Document.InvokeScript("copyTaskTrace",new object[]{null,false});};
        cutTextMenu.Click+=delegate{browser.Document.InvokeScript("copyTaskTrace",new object[]{null,true});};
        pasteTextMenu.Click+=delegate{browser.Document.InvokeScript("pasteTaskTrace",new object[]{null});};
        changeTimer.Tick+=delegate{NotifyChanged();};
        Disposed+=delegate{bridge.Disconnect();changeTimer.Dispose();clipboardMenu.Dispose();};
        browser.Navigating+=delegate(object sender,WebBrowserNavigatingEventArgs e){if(ready)e.Cancel=true;};
        browser.DocumentCompleted += delegate {
            if(browser.Document == null || browser.Document.GetElementById("progress-editor") == null) return;
            ready = true;
            browser.Document.ContextMenuShowing+=delegate(object sender,HtmlElementEventArgs e){
                e.ReturnValue=false;browser.Document.InvokeScript("rememberTaskTraceRange");
                SetContextImage(browser.Document.GetElementFromPoint(e.ClientMousePosition));
                bool selected=Convert.ToBoolean(browser.Document.InvokeScript("taskTraceHasSelection"));
                copyTextMenu.Enabled=selected;cutTextMenu.Enabled=selected&&!readOnly;pasteTextMenu.Enabled=!readOnly;
                var point=System.Windows.Forms.Cursor.Position;FloatingUi.Post(this,new Action(delegate{if(!IsDisposed)clipboardMenu.Show(point);}));
            };
            AttachChangeEvents();
            ApplyHtml();
            SetReadOnly(readOnly);
        };
        browser.DocumentText = "<!doctype html><html><head><meta charset=\"utf-8\"><meta http-equiv=\"X-UA-Compatible\" content=\"IE=edge\"><style>html,body{height:100%;margin:0;background:#fff;font-family:Segoe UI,Microsoft YaHei,sans-serif;font-size:14px}#progress-editor{box-sizing:border-box;min-height:100%;padding:10px;outline:0;overflow-wrap:anywhere}#progress-editor img{display:inline-block;max-width:96%;max-height:260px;margin:8px 2px;border:2px solid transparent;cursor:pointer;vertical-align:middle}#progress-editor img:hover,#progress-editor img:focus{border-color:#245ed2}p{margin:.35em 0}</style><script>var taskTraceCaret='\u200b';function taskTraceTestOpenFirstImage(){var images=document.getElementById('progress-editor').getElementsByTagName('img');if(!images.length)return false;var image=images[0];if(image.fireEvent)image.fireEvent('ondblclick');else{var e=document.createEvent('MouseEvents');e.initMouseEvent('dblclick',true,true,window,2,0,0,0,0,false,false,false,false,0,null);image.dispatchEvent(e);}return true;}function ensureTaskTraceImageCarets(){var e=document.getElementById('progress-editor'),images=e.getElementsByTagName('img');for(var i=0;i<images.length;i++){var image=images[i];if(!image.previousSibling||image.previousSibling.nodeName==='IMG')image.parentNode.insertBefore(document.createTextNode(taskTraceCaret),image);if(!image.nextSibling||image.nextSibling.nodeName==='IMG')image.parentNode.insertBefore(document.createTextNode(taskTraceCaret),image.nextSibling);}}function insertTaskTraceImage(src){var range=taskTraceRange()||taskTraceSavedRange;insertTaskTraceHtml('<img src=\"'+src+'\">',range);}</script></head><body><div id=\"progress-editor\" contenteditable=\"true\" ondblclick=\"return taskTraceOpenImage(event)\"></div></body></html>".Replace("</head>","<script>"+FloatingClipboard.Script+FloatingEditorHistory.Script+"</script></head>").Replace("contenteditable=\"true\"", "contenteditable=\"true\" onpaste=\"return pasteTaskTrace(event)\" onmousedown=\"return selectTaskTraceImage(event)\" onmouseup=\"return finishTaskTraceImageSelection(event)\" onkeyup=\"rememberTaskTraceRange()\"");
    }

    protected override void Dispose(bool disposing) {if(disposing){bridge.Disconnect();ready=false;}base.Dispose(disposing);}

    bool HandleClipboardShortcut(Keys keyData) {
        if(keyData==Keys.Tab || keyData==(Keys.Shift|Keys.Tab)) {
            if(IsDisposed || Disposing || !ready || browser.Document==null)return true;
            try {
                if(readOnly) {
                    var form=FindForm();if(form!=null)form.SelectNextControl(browser,keyData==Keys.Tab,true,true,true);
                } else {
                    browser.Document.InvokeScript("indentTaskTrace",new object[]{keyData!=(Keys.Tab)});
                    NotifyChanged();
                }
            } catch(Exception error) {var handler=ClipboardFailed;if(handler!=null)handler(this,new ProgressClipboardErrorEventArgs("缩进未能完成，原有内容已保留。"+error.Message));}
            return true;
        }
        if(!ready || browser.Document==null)return false;
        if(keyData==(Keys.Control|Keys.A) || keyData==(Keys.Alt|Keys.A)){browser.Document.InvokeScript("selectAllTaskTrace");return true;}
        if(keyData==(Keys.Control|Keys.C) || keyData==(Keys.Control|Keys.X))return !Convert.ToBoolean(browser.Document.InvokeScript("copyTaskTrace",new object[]{null,keyData==(Keys.Control|Keys.X)}));
        if(keyData==(Keys.Control|Keys.Z) || keyData==(Keys.Control|Keys.Y) || keyData==(Keys.Control|Keys.Shift|Keys.Z)){browser.Document.InvokeScript(keyData==(Keys.Control|Keys.Z)?"undoTaskTrace":"redoTaskTrace");NotifyChanged();return true;}
        return false;
    }

    void SetContextImage(HtmlElement element) {
        contextImageHtml="";
        if(element!=null && String.Equals(element.TagName,"IMG",StringComparison.OrdinalIgnoreCase)) {
            string source=element.GetAttribute("src");
            if(source.StartsWith("data:image/",StringComparison.OrdinalIgnoreCase))contextImageHtml="<img src=\""+WebUtility.HtmlEncode(source)+"\">";
        }
        imageCopySeparator.Visible=copyImageMenu.Visible=copyImageMenu.Enabled=contextImageHtml!="";
    }
    internal bool CopyFirstImageForTest(){if(!ready || browser.Document.Images.Count==0)return false;SetContextImage(browser.Document.Images[0]);if(!copyImageMenu.Enabled)return false;copyImageMenu.PerformClick();return true;}

    void QueueImageDoubleClick(string source,string retainedSource,int view) {
        if(IsDisposed || !IsHandleCreated)return;
        FloatingUi.Post(this,new Action(delegate {
            if(IsDisposed)return;imageDoubleClickCount++;var handler=ImageDoubleClicked;
            int version=ChangeVersion;
            var image=new ProgressEditorImageEventArgs(source,retainedSource,delegate(bool finished){if(IsDisposed || !ready || browser.Document==null)return;if(version==changeVersion)browser.Document.InvokeScript("restoreTaskTraceImageView",new object[]{view,finished});else if(finished)browser.Document.InvokeScript("discardTaskTraceImageView",new object[]{view});});
            if(handler!=null)handler(this,image);
            image.RestoreEditorView(handler==null);
        }));
    }

    static string CleanHtml(string value) {
        value=value??"";if(value.IndexOf('\u200b')>=0)value=value.Replace("\u200b","");
        return value.IndexOf("&#",StringComparison.Ordinal)<0?value:Regex.Replace(value,@"&#(?:8203|x200b);","",RegexOptions.IgnoreCase);
    }

    void AttachChangeEvents() {
        var editor = browser.Document.GetElementById("progress-editor");
        if(editor == null) return;
        EventHandler changed = delegate { QueueChanged(); };
        // MSHTML omits input for some IME, delete and paste paths. Read once on
        // the next short tick after any editing event; unchanged selection is a no-op.
        foreach(string name in new[]{"oninput","onkeyup","oncut","onpaste","ondrop","oncompositionend"})
            editor.AttachEventHandler(name, changed);
        // DOM mutations also cover MSHTML editing paths that omit input/keyup
        // (IME, drag/drop and changes inside embedded inline media).
        browser.Document.InvokeScript("eval",new object[]{"if(window.taskTraceChangeObserver)taskTraceChangeObserver.disconnect();if(window.MutationObserver){window.taskTraceChangeObserver=new MutationObserver(function(){window.external.NotifyPaste();});taskTraceChangeObserver.observe(document.getElementById('progress-editor'),{childList:true,characterData:true,subtree:true,attributes:true,attributeFilter:['src','href','data-tasktrace-src']});}"});
    }

    void ApplyHtml() {
        if(!ready || browser.Document == null) return;
        var editor = browser.Document.GetElementById("progress-editor");
        if(editor == null) return;
        changing = true;changeTimer.Stop();
        try {
            editor.InnerHtml = pendingHtml ?? "";
            browser.Document.InvokeScript("eval",new object[]{"taskTraceSavedRange=null;resetTaskTraceImageViews();resetTaskTracePastes();window.getSelection().removeAllRanges();"});
            browser.Document.InvokeScript("ensureTaskTraceImageCarets");
            browser.Document.InvokeScript("resetTaskTraceHistory");
            observedHtml = CleanHtml(editor.InnerHtml);
        } finally {changing = false;}
    }

    void QueueChanged(){if(IsDisposed || Disposing || changing || !ready || changeTimer.Enabled)return;changeTimer.Start();}

    static bool EmptyPlaceholder(string value) {
        return String.IsNullOrEmpty(value) || (value.Length<=6 && Regex.IsMatch(value,@"^<br ?/?>$",RegexOptions.IgnoreCase));
    }

    void NotifyChanged() {
        if(IsDisposed || Disposing)return;
        changeTimer.Stop();
        if(notifying || changing || !ready || browser.Document == null)return;
        var editor=browser.Document.GetElementById("progress-editor");
        string current=editor==null?CleanHtml(pendingHtml):CleanHtml(editor.InnerHtml);
        if(String.Equals(current,observedHtml,StringComparison.Ordinal))return;
        // MSHTML inserts or removes one placeholder BR on focus. Propagating
        // that empty-to-empty transition would reset the other window's range,
        // undo stack and pending clipboard insertions.
        if(EmptyPlaceholder(observedHtml) && EmptyPlaceholder(current)){observedHtml=current;return;}
        observedHtml=current;changeVersion++;
        notifying=true;try{if(HtmlChanged != null)HtmlChanged(this,EventArgs.Empty);}finally{notifying=false;}
    }

    public string Html {
        get {
            if(!notifying && FlushLinkedChanges!=null)FlushLinkedChanges();
            if(notifying)return observedHtml;
            if(!ready || browser.Document == null) return pendingHtml ?? "";
            var editor = browser.Document.GetElementById("progress-editor");
            return editor == null ? CleanHtml(pendingHtml) : CleanHtml(editor.InnerHtml);
        }
        set {
            pendingHtml = value ?? ""; ApplyHtml();
            var handler=ContentReplaced;if(handler!=null)handler(this,EventArgs.Empty);
        }
    }

    internal async Task<bool> FinishPaste(Label feedback) {
        if(!IsPastePending)return true;
        feedback.Text="正在读取粘贴的图文，请稍候。";
        var wait=System.Diagnostics.Stopwatch.StartNew();
        // Keep the active document editable until its queued insertion has run.
        while(!IsDisposed && IsPastePending && wait.Elapsed<TimeSpan.FromSeconds(15))
            await Task.Delay(40);
        if(IsDisposed)return false;
        if(IsPastePending)throw new TimeoutException("读取粘贴内容超时，当前输入已保留。请在图文准备好后重试。");
        return true;
    }
    internal bool HasOwnPendingPaste {get{return ready && browser.Document!=null && Convert.ToBoolean(browser.Document.InvokeScript("eval",new object[]{"taskTracePasteOrder.length>0"}));}}
    internal bool IsPastePending {get{return HasOwnPendingPaste || (LinkedPastePending!=null && LinkedPastePending());}}
    public int ImageCount { get { return !ready || browser.Document==null?Regex.Matches(pendingHtml??"",@"<img\b",RegexOptions.IgnoreCase).Count:browser.Document.Images.Count; } }
    // Some embedded-browser input paths omit oninput; saving must inspect the live document.
    public int ChangeVersion { get { if(FlushLinkedChanges!=null)FlushLinkedChanges();NotifyChanged();return changeVersion; } }
    internal int ImageDoubleClickCountForTest { get { return imageDoubleClickCount; } }

    public void InsertImage(byte[] bytes) {
        if(bytes == null || bytes.Length == 0 || !ready || browser.Document == null) return;
        browser.Document.InvokeScript("insertTaskTraceImage", new object[] { "data:image/png;base64," + Convert.ToBase64String(bytes) });
        NotifyChanged();
    }

    public void SetReadOnly(bool value) {
        bool changed=readOnly!=value;
        readOnly=value;
        if(ready && browser.Document!=null) {
            var editor=browser.Document.GetElementById("progress-editor");
            if(editor!=null)editor.SetAttribute("contentEditable",value?"false":"true");
        }
        var handler=ReadOnlyChanged;if(changed && handler!=null)handler(this,EventArgs.Empty);
    }

    internal void FlushChangesForLink() { NotifyChanged(); }

    internal void ApplyLinkedHtml(string html,bool userEdit) {
        if(String.Equals(Html,html,StringComparison.Ordinal))return;
        Html=html;
        if(userEdit) {
            changeVersion++;
            var handler=HtmlChanged;if(handler!=null)handler(this,EventArgs.Empty);
        }
    }

    internal ProgressHtmlEditor CreateLinkedEditor() {
        var editor=new ProgressHtmlEditor(bridge.ReadClipboardHtml,bridge.WriteClipboardHtml);
        editor.bridge.ReadClipboardHtmlAsync=bridge.ReadClipboardHtmlAsync;
        return editor;
    }

    internal void ForwardLinkedImage(ProgressEditorImageEventArgs image) {
        var handler=ImageDoubleClicked;if(handler!=null)handler(this,image);
    }

    internal void ForwardLinkedClipboardError(ProgressClipboardErrorEventArgs error) {
        var handler=ClipboardFailed;if(handler!=null)handler(this,error);
    }

    public void FocusEditor() {
        if(ready && browser.Document != null) {
            var editor = browser.Document.GetElementById("progress-editor");
            if(editor != null) editor.Focus();
        }
        browser.Focus();
    }

    internal bool SimulateFirstImageDoubleClickForTest() {
        if(!ready || browser.Document==null)return false;
        try{return Convert.ToBoolean(browser.Document.InvokeScript("taskTraceTestOpenFirstImage"));}catch{return false;}
    }

    internal bool SimulateUserHtmlForTest(string value) {
        if(!ready || browser.Document==null)return false;
        var editor=browser.Document.GetElementById("progress-editor");if(editor==null)return false;
        editor.InnerHtml=value??"";NotifyChanged();return true;
    }
}

internal sealed partial class FloatingWindow {
    sealed class TaskTextConflict : Exception {
        internal readonly string Latest;
        internal TaskTextConflict(string field,string latest) : base(Explain(field,latest)) {Latest=latest;}
        static string Explain(string field,string latest) {
            if(field=="title")return "最新名称为“"+latest+"”。其他窗口或协作成员已修改名称，输入已保留。";
            string text=Plain(latest).Replace("\r"," ").Replace("\n"," ").Trim();
            int images=ProgressEditorImageKeys(latest).Count;
            if(images>0)text+="（"+images+" 张图片）";
            return "输入已保留，可查看已保存描述。最新内容为"+(text==""?"（空）":text);
        }
    }
    static bool SameTaskText(string field,string left,string right) {
        return String.Equals(left,right,StringComparison.Ordinal) || (field=="description" && SameProgressEditorContent(left,right));
    }
    static string CurrentTaskText(Dictionary<string,object> task,string field) {
        return task.ContainsKey(field)?Convert.ToString(task[field]):"";
    }
    // The initial read avoids unnecessary uploads. Only the test in the same
    // PATCH as the replacement guards against changes while a save is in flight.
    static async Task<string> WriteTaskText(long id,string field,string original,string input,
        Func<string,string,object,Task<Dictionary<string,object>>> request,Func<Task<string>> prepare=null) {
        string path="/tasks/"+id;
        string current=CurrentTaskText(await request("GET",path,null),field);
        if(SameTaskText(field,current,input))return current;
        if(current!=original)throw new TaskTextConflict(field,current);
        string value=prepare==null?input:await prepare();
        if(SameTaskText(field,current,value))return current;
        Exception failure;
        try {
            var saved=await request("PATCH",path,new object[]{
                new{op="test",path="/"+field,value=current},
                new{op="replace",path="/"+field,value=value}
            });
            return saved.ContainsKey(field)?CurrentTaskText(saved,field):value;
        } catch(Exception error) {
            var api=error as FloatingApiException;
            if(!(error is HttpRequestException || error is TimeoutException ||
                (api!=null && !api.SessionRenewal && (api.Status==422 || api.Status==409 || api.Status==412 || api.Status>=500))))throw;
            failure=error;
        }
        // Never replay a stale replacement. A matching value can be a
        // concurrent identical save or a committed write with a lost reply.
        current=CurrentTaskText(await request("GET",path,null),field);
        if(SameTaskText(field,current,value))return current;
        if(current!=original)throw new TaskTextConflict(field,current);
        throw failure;
    }
    internal static Task<string> WriteTaskName(long id,string original,string title,Func<string,string,object,Task<Dictionary<string,object>>> request) {
        return WriteTaskText(id,"title",original,title,request);
    }
    async Task<string> SaveTaskName(long id,string original,string title) {
        using(BeginFloatingSave())return await WriteTaskName(id,original,title,(method,path,body)=>Api(method,path,body));
    }

    async Task ShowSavedTaskDescription(long id,string html,Form owner) {
        using(var viewer=DpiDialog(new Form{Text="已保存的任务描述",Width=580,Height=420,Font=Font,TopMost=TopMost,ShowInTaskbar=true})) {
            var content=new ProgressHtmlEditor{Dock=DockStyle.Fill,AccessibleName="已保存的任务描述（只读）"};
            content.SetReadOnly(true);
            content.Html=await PrepareTaskDescriptionEditorHtml(id,html);
            if(owner.IsDisposed)return;
            content.ImageDoubleClicked+=async delegate(object sender,ProgressEditorImageEventArgs image) {
                try{await ShowProgressEditorImage(image,viewer,"任务描述图片");}
                catch(Exception error){if(!viewer.IsDisposed)viewer.Text="图片预览失败："+error.Message;}
            };
            viewer.Controls.Add(content);
            FormClosedEventHandler close=delegate{if(!viewer.IsDisposed)viewer.Close();};
            owner.FormClosed+=close;
            try{await ShowEditorWindowAsync(viewer,owner);}
            finally{owner.FormClosed-=close;}
        }
    }

    GalleryImage ProgressEditorGalleryImage(ProgressEditorImageEventArgs image,string caption) {
        foreach(string raw in new[]{image.RetainedSource,image.Source}.Where(value=>!String.IsNullOrWhiteSpace(value)).Distinct()) {
            string path=AttachmentPath(raw);if(path!=null)return new GalleryImage{Source=path,Caption=caption};
            var dataImage=Regex.Match(raw,@"^data:image/(?:png|jpe?g|gif|bmp);base64,(?<data>[A-Za-z0-9+/=\s]+)$",RegexOptions.IgnoreCase);
            if(dataImage.Success)try{return new GalleryImage{Bytes=Convert.FromBase64String(Regex.Replace(dataImage.Groups["data"].Value,@"\s","")),Caption=caption};}catch{}
        }
        return null;
    }

    async Task ShowProgressEditorImage(ProgressEditorImageEventArgs image,Form owner,string caption) {
        try {
            var galleryImage=ProgressEditorGalleryImage(image,caption);
            if(galleryImage==null)throw new Exception("图片无法读取，请保存其他内容后重试。");
            await ShowImagePreview(galleryImage,owner);
        }finally{image.RestoreEditorView(true);}
    }

    static string TaskDescriptionEditorHtml(string html) {
        string safe=html??"";
        safe=Regex.Replace(safe,@"<(script|style|iframe|object|embed|svg|math|template|noscript|textarea|select|button|form)\b[^>]*>.*?</\1\s*>","",RegexOptions.IgnoreCase|RegexOptions.Singleline);
        safe=Regex.Replace(safe,@"</?(?:script|style|iframe|object|embed|svg|math|template|noscript|textarea|select|button|form|input)\b[^>]*>","",RegexOptions.IgnoreCase|RegexOptions.Singleline);
        safe=Regex.Replace(safe,@"\s+(?:on[a-z0-9_-]+)\s*=\s*(?:""[^""]*""|'[^']*'|[^\s>]+)","",RegexOptions.IgnoreCase);
        safe=Regex.Replace(safe,@"\s+(href|src)\s*=\s*([""'])\s*javascript:[\s\S]*?\2","",RegexOptions.IgnoreCase);
        safe=Regex.Replace(safe,@"\s+style\s*=\s*(?:""([^""]*)""|'([^']*)'|([^\s>]+))",delegate(Match match){return SafeIndentStyle(match.Groups[1].Value+match.Groups[2].Value+match.Groups[3].Value);},RegexOptions.IgnoreCase);
        return safe;
    }

    static string SafeIndentStyle(string style) {
        var values=Regex.Matches(style??"",@"(?:^|;)\s*(margin-left|padding-left|text-indent)\s*:\s*(-?\d+(?:\.\d+)?(?:px|pt|em|rem))\s*(?=;|$)",RegexOptions.IgnoreCase).Cast<Match>().Select(match=>match.Groups[1].Value.ToLowerInvariant()+":"+match.Groups[2].Value.ToLowerInvariant());
        string safe=String.Join(";",values);return safe==""?"":" style=\""+safe+"\"";
    }
    static readonly Regex InlineImageData=new Regex(@"^data:image/(?<type>png|jpe?g|gif|bmp);base64,(?<data>[A-Za-z0-9+/=\s]+)$",RegexOptions.IgnoreCase);
    async Task<string> PrepareInlineEditorHtml(long taskId,string html,bool description,bool allowOtherTaskAttachments=false) {
        string safe=description?TaskDescriptionEditorHtml(html):ProgressSnapshotHtml(html??"",taskId);var output=new StringBuilder();int cursor=0;
        foreach(Match image in EditorImageTag.Matches(safe)) {
            output.Append(safe.Substring(cursor,image.Index-cursor));cursor=image.Index+image.Length;
            string retained=null;
            foreach(string source in EditorImageSources(image.Value)) {
                retained=AttachmentPath(source);
                if(retained!=null)break;
                // A legacy note can contain an inline picture without a server ID.
                // Keep it in place for the normal upload on the next note edit.
                if(allowOtherTaskAttachments && InlineImageData.IsMatch(source)) {
                    output.Append("<img src=\"").Append(WebUtility.HtmlEncode(source)).Append("\">");
                    break;
                }
            }
            if(retained==null || (!allowOtherTaskAttachments && !Regex.IsMatch(retained,@"^/api/v2/tasks/"+taskId+@"/attachments/[1-9][0-9]*$")))continue;
            try {
                byte[] bytes=await DownloadImage(retained);
                output.Append("<img src=\"data:image/png;base64,").Append(Convert.ToBase64String(bytes)).Append("\" data-tasktrace-src=\"").Append(WebUtility.HtmlEncode(retained.Replace("/api/v2/","/api/v1/"))).Append("\" alt=\"").Append(description?"任务描述图片":"进展图片").Append("\">");
            } catch(OperationCanceledException){throw;} catch {
                // A failed preview is still an attachment. Keep its position and ID
                // without embedding the error message as user-authored progress.
                output.Append("<img data-tasktrace-src=\"").Append(WebUtility.HtmlEncode(retained.Replace("/api/v2/","/api/v1/")))
                    .Append("\" alt=\"图片暂时无法加载，双击重试\" title=\"双击重新查看原图\">");
            }
        }
        output.Append(safe.Substring(cursor));return await PrepareInlineEditorFiles(output.ToString());
    }

    Task<string> PrepareProgressEditorHtml(long taskId,string html) {return PrepareInlineEditorHtml(taskId,html,false);}
    Task<string> PrepareTaskDescriptionEditorHtml(long taskId,string html) {return PrepareInlineEditorHtml(taskId,html,true);}
    Task<string> PrepareOutstandingNoteEditorHtml(long taskId,string html) {return PrepareInlineEditorHtml(taskId,html,true,true);}

    Task<long> UploadProgressEditorImage(long taskId,byte[] bytes,string extension,Dictionary<string,long> uploaded=null) {
        return UploadInlineDraftAttachment(taskId,bytes,"tasktrace-progress-"+Guid.NewGuid().ToString("N")+"."+extension,extension=="jpg"?"image/jpeg":"image/"+extension,uploaded,false);
    }

    async Task<string> PersistInlineEditorImages(long taskId,string html,bool description,Dictionary<string,long> uploaded=null) {
        html=await PersistInlineEditorFiles(taskId,html??"",uploaded);
        var output=new StringBuilder();int cursor=0;
        foreach(Match image in EditorImageTag.Matches(html??"")) {
            output.Append((html??"").Substring(cursor,image.Index-cursor));cursor=image.Index+image.Length;
            string retained=ReferenceAttribute(image.Value,"data-tasktrace-src")??"";
            if(Regex.IsMatch(retained,@"^/api/v[12]/tasks/"+taskId+@"/attachments/[1-9][0-9]*$")) {
                output.Append("<img src=\"").Append(WebUtility.HtmlEncode(retained.Replace("/api/v2/","/api/v1/"))).Append("\" alt=\"").Append(description?"任务描述图片":"进展图片").Append("\">");continue;
            }
            string source=ReferenceAttribute(image.Value,"src")??"";
            var dataImage=InlineImageData.Match(source);
            if(!dataImage.Success && AttachmentPath(retained)!=null)
                throw new Exception("引用的其他任务图片尚未加载，已保留输入。请恢复连接后再保存，或移除该图片。");
            if(dataImage.Success) {
                string extension=dataImage.Groups["type"].Value.ToLowerInvariant();if(extension=="jpeg")extension="jpg";
                long attachmentId=await UploadProgressEditorImage(taskId,Convert.FromBase64String(Regex.Replace(dataImage.Groups["data"].Value,@"\s","")),extension,uploaded);
                output.Append("<img src=\"/api/v1/tasks/").Append(taskId).Append("/attachments/").Append(attachmentId).Append("\" alt=\"").Append(description?"任务描述图片":"进展图片").Append("\">");
            }
        }
        output.Append((html??"").Substring(cursor));string saved=output.ToString();return description?TaskDescriptionEditorHtml(saved):ProgressSnapshotHtml(saved,taskId);
    }

    Task<string> PersistProgressEditorImages(long taskId,string html,Dictionary<string,long> uploaded=null) {return PersistInlineEditorImages(taskId,html,false,uploaded);}
    Task<string> PersistTaskDescriptionEditorImages(long taskId,string html,Dictionary<string,long> uploaded=null) {return PersistInlineEditorImages(taskId,html,true,uploaded);}
    Task<string> PersistOutstandingNoteEditorImages(long taskId,string html,Dictionary<string,long> uploaded) {return PersistInlineEditorImages(taskId,html,true,uploaded);}
}

internal sealed partial class FloatingWindow {
    sealed class FloatingTeamMarker { public string id; public string author; }
    // A copied checklist row, activity snapshot or reference may contain
    // someone else's marker. Older editors place the real one before references.
    static readonly Regex TeamCommentIdentity=new Regex(@"<!--tasktrace-team:([A-Za-z0-9_-]+)-->");
    static Match RecordTeamMarker(string html) {
        var first=TeamCommentIdentity.Match(html);
        if(!first.Success || first.Index+first.Length==html.Length)return first;
        bool checklist=IsSharedComment(html);
        string container=null;
        int depth=0;
        foreach(Match token in ProgressTags.Matches(html)) {
            string tag=token.Value;
            if(tag.StartsWith("<!--",StringComparison.Ordinal)) {
                if(depth==0) {
                    var marker=TeamCommentIdentity.Match(tag);
                    if(marker.Success && marker.Length==tag.Length)return marker;
                }
                continue;
            }
            var parts=Regex.Match(tag,@"^<(/?)([a-z][a-z0-9:_-]*)(?=[\s/>])",RegexOptions.IgnoreCase);
            if(!parts.Success)continue;
            string name=parts.Groups[2].Value.ToLowerInvariant();
            if(parts.Groups[1].Value=="/") {
                if(depth>0 && name==container)depth--;
                continue;
            }
            if(tag.EndsWith("/>",StringComparison.Ordinal))continue;
            if(depth>0) {
                if(name==container)depth++;
                continue;
            }
            if((checklist && (name=="ul" || name=="li")) || (name=="aside" && OutstandingAttribute(tag,"data-tasktrace-outstanding-note")!=null) ||
                OutstandingAttribute(tag,"data-tasktrace-review-change")=="1" || OutstandingAttribute(tag,"data-tasktrace-reference")=="1") {
                container=name;
                depth=1;
            }
        }
        return Match.Empty;
    }
    static FloatingTeamMarker ReadFloatingTeamMarker(string html) {
        var match=RecordTeamMarker(html??"");if(!match.Success)return null;
        try {string encoded=match.Groups[1].Value.Replace('-','+').Replace('_','/');encoded+=new string('=',(4-encoded.Length%4)%4);var marker=new JavaScriptSerializer().Deserialize<FloatingTeamMarker>(Encoding.UTF8.GetString(Convert.FromBase64String(encoded)));
            return marker==null || String.IsNullOrWhiteSpace(marker.id)?null:marker;}catch{return null;}
    }
    static string FloatingTeamMarkerHtml(string id,string author) {
        string value=new JavaScriptSerializer().Serialize(new FloatingTeamMarker{id=id,author=author??""});return "<!--tasktrace-team:"+Convert.ToBase64String(Encoding.UTF8.GetBytes(value)).TrimEnd('=').Replace('+','-').Replace('/','_')+"-->";
    }
    static List<string> TeamMergedIds(string html) {
        var heading=Regex.Match(html??"", @"<h3\b[^>]*>",RegexOptions.IgnoreCase);
        string ids=ReferenceAttribute(heading.Value,"data-tasktrace-team-merged")??"";
        return ids.Split(',').Select(value=>value.Trim()).Where(value=>value!="").ToList();
    }
}

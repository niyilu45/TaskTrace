// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Windows.Forms;

internal sealed partial class FloatingWindow {
    NewTaskEntryClickFilter newTaskEntryClickFilter;
    int newTaskEntryGeneration;

    void InitializeNewTaskEntryDismissal() {
        addRow.VisibleChanged+=delegate {
            if(addRow.Visible) {
                if(newTaskEntryClickFilter==null) {
                    newTaskEntryClickFilter=new NewTaskEntryClickFilter(this);
                    Application.AddMessageFilter(newTaskEntryClickFilter);
                }
            } else DisposeNewTaskEntryDismissal();
        };
        addRow.Leave+=delegate {QueueEmptyNewTaskDismissal(false);};
        Deactivate+=delegate {QueueEmptyNewTaskDismissal(true);};
    }
    void DisposeNewTaskEntryDismissal() {
        if(newTaskEntryClickFilter==null)return;
        Application.RemoveMessageFilter(newTaskEntryClickFilter);
        newTaskEntryClickFilter=null;
    }
    bool NewTaskEntryHasChanges() {
        return !String.IsNullOrWhiteSpace(entry.Text) || entryPriority.SelectedIndex!=defaultPriority;
    }
    void QueueEmptyNewTaskDismissal(bool clickedOutside) {
        if(closing || IsDisposed || busy || addRow==null || !addRow.Visible || NewTaskEntryHasChanges())return;
        int generation=newTaskEntryGeneration;
        // Let the original click/focus transition finish before changing the layout.
        FloatingUi.Post(this,delegate {
            if(generation!=newTaskEntryGeneration || closing || IsDisposed || busy || addRow.IsDisposed || NewTaskEntryHasChanges())return;
            if(clickedOutside || !addRow.ContainsFocus)HideNewTaskEditor();
        });
    }
    void NewTaskEntryMouseDown(Control target) {
        if(target!=null && (target==newTaskButton || newTaskButton.Contains(target) || target==addRow || addRow.Contains(target)))return;
        // The native ComboBox popup is not necessarily represented by a Control.
        if(target==null && entryPriority.DroppedDown)return;
        QueueEmptyNewTaskDismissal(true);
    }
    sealed class NewTaskEntryClickFilter : IMessageFilter {
        readonly FloatingWindow window;
        internal NewTaskEntryClickFilter(FloatingWindow window){this.window=window;}
        public bool PreFilterMessage(ref Message message) {
            switch(message.Msg) {
                case 0x201: case 0x204: case 0x207: case 0x20B:
                case 0xA1: case 0xA4: case 0xA7: case 0xAB:
                    if(!window.closing && !window.IsDisposed && window.addRow!=null && window.addRow.Visible)
                        window.NewTaskEntryMouseDown(Control.FromChildHandle(message.HWnd));
                    break;
            }
            return false;
        }
    }
}

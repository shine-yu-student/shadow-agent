package main

import (
	_ "embed"
	"fmt"
	"github.com/ebitengine/purego"
	"strings"
	"unsafe"
)

//go:embed window.ui
var layout string

//go:embed window.css
var style string

// The only handles passed to GTK are pointers returned by GTK itself.
// All GTK calls and callbacks take place on the main OS thread.
type widget = uintptr
type iter [24]uintptr

var (
	setPlaceholder, windowTitle func(widget, string)
	comboSet                    func(widget, int32)
	comboGet                    func(widget) int32
	styleContext                func(widget) widget
	sampleColor                 func(widget, *[4]float32)
	selectedRow                 func(widget) widget
	selectRow                   func(widget, widget)
	rowAt                       func(widget, int32) widget
	buttonLabel                 func(widget, string)
	chooserFiles                func(widget) widget
	setMultiple                 func(widget, int32)
	modelCount                  func(widget) uint32
	modelItem                   func(widget, uint32) widget

	checkActive                    func(widget) int32
	setCheck                       func(widget, int32)
	schemaSource                   func() widget
	schemaFind                     func(widget, string, int32) widget
	schemaUnref                    func(widget)
	setModal                       func(widget, int32)
	focus                          func(widget) int32
	listAppend, listRemove         func(widget, widget)
	rowIndex                       func(widget) int32
	firstChild                     func(widget) widget
	newLabel                       func(string) widget
	ellipsize, chars               func(widget, int32)
	align                          func(widget, float32)
	gtkInit                        func() int32
	builderNew                     func(string, int) widget
	builderGet                     func(widget, string) widget
	present, windowDestroy         func(widget)
	addClass, removeClass          func(widget, string)
	visible, sensitive             func(widget, int32)
	labelText, editSet             func(widget, string)
	editText                       func(widget) string
	viewBuffer                     func(widget) widget
	bufferSet                      func(widget, string, int32)
	bounds                         func(widget, *iter, *iter)
	bufferGet                      func(widget, *iter, *iter, int32) *byte
	modified                       func(widget) int32
	setModified                    func(widget, int32)
	stackAdd                       func(widget, widget, string) widget
	stackShow                      func(widget, string)
	chooserNew                     func(string, widget, int32, string, string) widget
	chooserFile                    func(widget) widget
	nativeShow, nativeDestroy      func(widget)
	filePath                       func(widget) *byte
	getDisplay                     func() widget
	cssNew                         func() widget
	loadCSS                        func(widget, string, int)
	setCSS                         func(widget, widget, uint32)
	signalConnect                  func(widget, string, uintptr, uintptr, uintptr, uint32) uintptr
	unref                          func(widget)
	freeMem                        func(*byte)
	mainNew                        func(uintptr, int32) widget
	mainRun, mainQuit, mainRelease func(widget)
	timeout                        func(uint32, uintptr, uintptr) uint32
	removeSource                   func(uint32) int32
)

func bindGTK() (err error) {
	handles, err := loadGTK()
	if err != nil {
		return err
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("GTK 4 函数加载失败，%v", r)
		}
	}()
	bindings := []map[string]any{
		{"gtk_window_set_title": &windowTitle, "gtk_widget_get_style_context": &styleContext, "gtk_style_context_get_color": &sampleColor, "gtk_entry_set_placeholder_text": &setPlaceholder, "gtk_combo_box_get_active": &comboGet, "gtk_combo_box_set_active": &comboSet, "gtk_list_box_get_selected_row": &selectedRow, "gtk_list_box_select_row": &selectRow, "gtk_list_box_get_row_at_index": &rowAt, "gtk_button_set_label": &buttonLabel,
			"gtk_file_chooser_get_files": &chooserFiles, "gtk_file_chooser_set_select_multiple": &setMultiple, "gtk_check_button_get_active": &checkActive, "gtk_check_button_set_active": &setCheck, "gtk_native_dialog_set_modal": &setModal, "gtk_widget_grab_focus": &focus, "gtk_list_box_append": &listAppend, "gtk_list_box_remove": &listRemove, "gtk_list_box_row_get_index": &rowIndex,
			"gtk_widget_get_first_child": &firstChild, "gtk_label_new": &newLabel, "gtk_label_set_ellipsize": &ellipsize,
			"gtk_label_set_max_width_chars": &chars, "gtk_label_set_xalign": &align,
			"gtk_init_check": &gtkInit, "gtk_builder_new_from_string": &builderNew, "gtk_builder_get_object": &builderGet,
			"gtk_window_present": &present, "gtk_window_destroy": &windowDestroy,
			"gtk_widget_add_css_class": &addClass, "gtk_widget_remove_css_class": &removeClass, "gtk_widget_set_visible": &visible, "gtk_widget_set_sensitive": &sensitive,
			"gtk_label_set_text": &labelText, "gtk_editable_set_text": &editSet, "gtk_editable_get_text": &editText,
			"gtk_text_view_get_buffer": &viewBuffer, "gtk_text_buffer_set_text": &bufferSet, "gtk_text_buffer_get_bounds": &bounds,
			"gtk_text_buffer_get_text": &bufferGet, "gtk_text_buffer_get_modified": &modified, "gtk_text_buffer_set_modified": &setModified,
			"gtk_stack_add_named": &stackAdd, "gtk_stack_set_visible_child_name": &stackShow,
			"gtk_file_chooser_native_new": &chooserNew, "gtk_file_chooser_get_file": &chooserFile, "gtk_native_dialog_show": &nativeShow,
			"gtk_native_dialog_destroy": &nativeDestroy,
			"gdk_display_get_default":   &getDisplay, "gtk_css_provider_new": &cssNew,
			"gtk_css_provider_load_from_data": &loadCSS, "gtk_style_context_add_provider_for_display": &setCSS},
		{"g_signal_connect_data": &signalConnect, "g_object_unref": &unref},
		{"g_free": &freeMem, "g_main_loop_new": &mainNew, "g_main_loop_run": &mainRun, "g_main_loop_quit": &mainQuit,
			"g_main_loop_unref": &mainRelease, "g_timeout_add": &timeout, "g_source_remove": &removeSource},
		{"g_list_model_get_n_items": &modelCount, "g_list_model_get_item": &modelItem, "g_file_get_path": &filePath, "g_settings_schema_source_get_default": &schemaSource, "g_settings_schema_source_lookup": &schemaFind, "g_settings_schema_unref": &schemaUnref}}
	for i, table := range bindings {
		for name, ptr := range table {
			purego.RegisterLibFunc(ptr, handles[i], name)
		}
	}
	return nil
}
func flag(v bool) int32 {
	if v {
		return 1
	}
	return 0
}
func take(ptr *byte) string {
	if ptr == nil {
		return ""
	}
	defer freeMem(ptr)
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(ptr), n)) != 0 {
		n++
	}
	return strings.ToValidUTF8(string(unsafe.Slice(ptr, n)), "�")
}
func getBuffer(w widget) string {
	b := viewBuffer(w)
	var start, end iter
	bounds(b, &start, &end)
	return take(bufferGet(b, &start, &end, 1))
}
func setBuffer(w widget, s string) {
	b := viewBuffer(w)
	bufferSet(b, s, -1)
	setModified(b, 0)
}
func on(w widget, sig string, cb func()) {
	signalConnect(w, sig, purego.NewCallback(func(a, b uintptr) uintptr { cb(); return 0 }), 0, 0, 0)
}

package compiler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// ScriptRunner applies a script to a working copy of the config. A runner may
// replay a recorded result without executing the script.
type ScriptRunner func(ctx context.Context, script string, config catalog.Config, profileName string) (ScriptOutcome, error)

// ScriptOutcome contains the config or the failure a script reported.
type ScriptOutcome struct {
	Config catalog.Config
	Error  *string
	Output []string // what it wrote to the console, one entry a call
}

// OverrideResult is the candidate after all overrides, before managed fields.
type OverrideResult struct {
	Config catalog.Config
	Notes  []string
	Output map[int64][]string // of each script, by the override's ID
}

// OverrideError identifies the stored override that failed.
type OverrideError struct {
	Item catalog.Override
	Err  error
}

func (e *OverrideError) Error() string { return fmt.Sprintf("「%s」：%v", e.Item.Name, e.Err) }
func (e *OverrideError) Unwrap() error { return e.Err }

func applyOverrides(ctx context.Context, config catalog.Config, items []catalog.Override, profileName string, runner ScriptRunner) (OverrideResult, error) {
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b catalog.Override) int {
		if a, b := overrideRank(a.Kind), overrideRank(b.Kind); a != b {
			return cmp.Compare(a, b)
		}
		if a.Priority != b.Priority {
			return cmp.Compare(a.Priority, b.Priority)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	out := OverrideResult{Config: copyOverrideConfig(config), Output: map[int64][]string{}}
	for _, item := range sorted {
		if err := ctx.Err(); err != nil {
			return OverrideResult{}, err
		}
		if err := out.apply(ctx, item, profileName, runner); err != nil {
			return OverrideResult{Output: out.Output}, &OverrideError{Item: item, Err: err}
		}
	}
	return out, nil
}

func overrideRank(kind string) int {
	switch kind {
	case "visual":
		return 0
	case "script":
		return 2
	default:
		return 1
	}
}

func (out *OverrideResult) apply(ctx context.Context, item catalog.Override, profileName string, runner ScriptRunner) error {
	if item.Kind == "script" {
		if runner == nil {
			return errors.New("当前平台无法运行脚本")
		}
		result, err := runner(ctx, item.Content, out.Config, profileName)
		if err != nil {
			return err
		}
		out.Output[item.ID] = result.Output
		if result.Error != nil {
			return errors.New(*result.Error)
		}
		if result.Config == nil {
			return errors.New("脚本没有返回配置")
		}
		out.Config = copyOverrideConfig(result.Config)
		return nil
	}

	doc, err := readOverride(item.Content)
	if err != nil {
		return err
	}
	if item.Kind == "visual" {
		return applyVisualOverride(out.Config, doc, &out.Notes)
	}
	return applyMergeOverride(out.Config, doc)
}

// readOverride reads an override's mapping; an empty one changes nothing.
func readOverride(content string) (catalog.YAMLMap, error) {
	value, err := catalog.DecodeYAML(content)
	if err != nil {
		return nil, fmt.Errorf("YAML 格式错误：%w", err)
	}
	doc, ok := value.(catalog.YAMLMap)
	if value != nil && !ok {
		return nil, errors.New("内容必须是键值对（映射）")
	}
	return doc, nil
}

func copyOverrideConfig(config catalog.Config) catalog.Config {
	out := make(catalog.Config, len(config))
	for key, value := range config {
		out[key] = copyOverrideValue(value)
	}
	return out
}

func copyOverrideValue(value any) any {
	switch value := value.(type) {
	case catalog.Config:
		return copyOverrideConfig(value)
	case map[string]catalog.Config:
		out := make(catalog.Config, len(value))
		for key, spec := range value {
			out[key] = copyOverrideConfig(spec)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for index, element := range value {
			out[index] = copyOverrideValue(element)
		}
		return out
	case []catalog.Config:
		out := make([]catalog.Config, len(value))
		for index, element := range value {
			out[index] = copyOverrideConfig(element)
		}
		return out
	case []string:
		return slices.Clone(value)
	default:
		return value
	}
}

func overrideList(value any) []any {
	switch value := value.(type) {
	case []any:
		return value
	case []string:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = item
		}
		return out
	case []catalog.Config:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = item
		}
		return out
	default:
		return nil
	}
}

func applyMergeOverride(out catalog.Config, patch catalog.YAMLMap) error {
	var normalized catalog.YAMLMap
	for _, field := range patch {
		normalized.Set(strings.ToLower(field.Key), field.Value)
	}
	type listOp struct {
		key     string
		prepend bool
		items   []any
	}
	var operations []listOp
	for _, field := range normalized {
		key := field.Key
		operation, target, _ := strings.Cut(key, "-")
		if items, ok := field.Value.([]any); ok &&
			(operation == "prepend" || operation == "append") &&
			(target == "rules" || target == "proxies" || target == "proxy-groups") {
			operations = append(operations, listOp{target, operation == "prepend", overrideList(catalog.PlainYAML(items))})
			continue
		}
		switch key {
		case "dns":
			current, hasMap := out[key].(catalog.Config)
			patch, isMap := field.Value.(catalog.YAMLMap)
			if hasMap && isMap {
				for _, inner := range patch {
					if strings.HasPrefix(inner.Key, "+") || strings.HasSuffix(inner.Key, "+") || strings.HasSuffix(inner.Key, "!") {
						mergeOverrideKey(current, inner.Key, inner.Value)
					} else {
						current[inner.Key] = catalog.PlainYAML(inner.Value)
					}
				}
				continue
			}
		case "hosts":
			out[key] = catalog.PlainYAML(field.Value)
			continue
		}
		mergeOverrideKey(out, key, field.Value)
	}
	for _, operation := range operations {
		current := overrideList(out[operation.key])
		if out[operation.key] != nil && current == nil {
			return fmt.Errorf("%q must be a list", operation.key)
		}
		if operation.prepend {
			out[operation.key] = joinOverrideLists(operation.items, current)
		} else if operation.key == "rules" {
			out[operation.key] = insertOverrideRules(current, operation.items)
		} else {
			out[operation.key] = joinOverrideLists(current, operation.items)
		}
	}
	return nil
}

func mergeOverrideKey(out catalog.Config, key string, value any) {
	if len(key) > 1 {
		if list, ok := value.([]any); ok {
			items := overrideList(catalog.PlainYAML(list))
			if rest, ok := strings.CutPrefix(key, "+"); ok {
				out[rest] = joinOverrideLists(items, overrideList(out[rest]))
				return
			}
			if rest, ok := strings.CutSuffix(key, "+"); ok {
				current := overrideList(out[rest])
				if rest == "rules" {
					out[rest] = insertOverrideRules(current, items)
				} else {
					out[rest] = joinOverrideLists(current, items)
				}
				return
			}
		}
		if rest, ok := strings.CutSuffix(key, "!"); ok {
			out[rest] = catalog.PlainYAML(value)
			return
		}
	}
	current, hasMap := out[key].(catalog.Config)
	next, isMap := value.(catalog.YAMLMap)
	if hasMap && isMap {
		for _, field := range next {
			mergeOverrideKey(current, field.Key, field.Value)
		}
		return
	}
	out[key] = catalog.PlainYAML(value)
}

func joinOverrideLists(first, second []any) []any {
	out := make([]any, 0, len(first)+len(second))
	return append(append(out, first...), second...)
}

func insertOverrideRules(rules, add []any) []any {
	index := slices.IndexFunc(rules, func(value any) bool {
		rule, ok := value.(string)
		return ok && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(rule)), "MATCH,")
	})
	if index < 0 {
		index = len(rules)
	}
	out := make([]any, 0, len(rules)+len(add))
	out = append(out, rules[:index]...)
	out = append(out, add...)
	return append(out, rules[index:]...)
}

func applyVisualOverride(out catalog.Config, patch catalog.YAMLMap, notes *[]string) error {
	for _, field := range patch {
		switch field.Key {
		case "prependRules", "appendRules", "deleteRules",
			"prependProxies", "appendProxies", "deleteProxies",
			"addGroups", "patchGroups", "deleteGroups", "dns", "sniffer", "tun", "hosts":
		default:
			*notes = append(*notes, fmt.Sprintf("可视化覆写：不认识的键「%s」已忽略", field.Key))
		}
	}
	for _, key := range []string{"proxies", "proxy-groups", "rules"} {
		if out[key] != nil && overrideList(out[key]) == nil {
			return fmt.Errorf("%q must be a list", key)
		}
	}
	list := func(key string) []any { return overrideList(catalog.PlainYAML(patch.Get(key))) }
	deletedProxies := overrideNames(list("deleteProxies"))
	deletedGroups := overrideNames(list("deleteGroups"))

	prepend, appendAfter := list("prependProxies"), list("appendProxies")
	proxies := make([]any, 0)
	proxies = append(proxies, prepend...)
	for _, item := range overrideList(out["proxies"]) {
		name, named := visualOverrideName(item)
		if !named || !deletedProxies[name] {
			proxies = append(proxies, item)
		}
	}
	proxies = append(proxies, appendAfter...)
	setVisualList(out, "proxies", proxies)
	var addedNames []any
	addedSet := make(map[string]bool, len(prepend)+len(appendAfter))
	for _, proxy := range joinOverrideLists(prepend, appendAfter) {
		if name, ok := visualOverrideName(proxy); ok {
			addedNames = append(addedNames, name)
			addedSet[name] = true
		}
	}

	groups := joinOverrideLists(list("addGroups"), nil)
	for _, item := range overrideList(out["proxy-groups"]) {
		name, named := visualOverrideName(item)
		if named && deletedGroups[name] {
			continue
		}
		if group, ok := item.(catalog.Config); ok {
			if members := overrideList(group["proxies"]); members != nil {
				kept := make([]any, 0, len(members))
				for _, member := range members {
					name := catalog.YAMLText(member)
					if !deletedGroups[name] && !deletedProxies[name] {
						kept = append(kept, member)
					}
				}
				group["proxies"] = kept
			}
		}
		groups = append(groups, item)
	}
	if patches, ok := patch.Get("patchGroups").(catalog.YAMLMap); ok {
		for _, field := range patches {
			i := slices.IndexFunc(groups, func(item any) bool {
				name, ok := visualOverrideName(item)
				return ok && name == field.Key
			})
			if i < 0 {
				*notes = append(*notes, fmt.Sprintf("可视化覆写：要修改的策略组「%s」不存在", field.Key))
				continue
			}
			if update, ok := field.Value.(catalog.YAMLMap); ok {
				group, ok := groups[i].(catalog.Config)
				if !ok {
					return fmt.Errorf("group %q must be a mapping", field.Key)
				}
				if err := applyMergeOverride(group, update); err != nil {
					return err
				}
			}
		}
	}
	if len(addedNames) != 0 {
		i := slices.IndexFunc(groups, func(item any) bool {
			group, ok := item.(catalog.Config)
			return ok && strings.EqualFold(catalog.YAMLText(group["type"]), "select")
		})
		if i >= 0 {
			group := groups[i].(catalog.Config)
			members := overrideList(group["proxies"])
			if group["proxies"] != nil && members == nil {
				return errors.New("group members must be a list")
			}
			kept := joinOverrideLists(addedNames, nil)
			for _, member := range members {
				name, ok := member.(string)
				if !ok || !addedSet[name] {
					kept = append(kept, member)
				}
			}
			group["proxies"] = kept
		}
	}
	setVisualList(out, "proxy-groups", groups)

	deletedRules := overrideNames(list("deleteRules"))
	rules := joinOverrideLists(list("prependRules"), nil)
	for _, rule := range overrideList(out["rules"]) {
		if !deletedRules[strings.TrimSpace(catalog.YAMLText(rule))] {
			rules = append(rules, rule)
		}
	}
	setVisualList(out, "rules", insertOverrideRules(rules, list("appendRules")))

	for _, key := range []string{"dns", "sniffer", "hosts"} {
		update, isMap := patch.Get(key).(catalog.YAMLMap)
		if !isMap {
			continue
		}
		if current, hasMap := out[key].(catalog.Config); hasMap && key != "hosts" {
			if err := applyMergeOverride(current, update); err != nil {
				return err
			}
		} else {
			out[key] = catalog.PlainYAML(update)
		}
	}
	if update, ok := patch.Get("tun").(catalog.YAMLMap); ok {
		tun, ok := out["tun"].(catalog.Config)
		if !ok {
			tun = catalog.Config{}
		}
		for _, field := range update {
			if field.Key != "enable" {
				tun[field.Key] = catalog.PlainYAML(field.Value)
			}
		}
		out["tun"] = tun
	}
	return nil
}

func setVisualList(out catalog.Config, key string, list []any) {
	if _, exists := out[key]; exists || len(list) != 0 {
		out[key] = list
	}
}

func overrideNames(items []any) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		out[catalog.YAMLText(item)] = true
	}
	return out
}

func visualOverrideName(item any) (string, bool) {
	if m, ok := item.(catalog.Config); ok {
		item = m["name"]
	}
	name, ok := item.(string)
	return name, ok
}

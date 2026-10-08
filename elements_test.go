package validator

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type elemLine struct {
	SKU      string `validate:"required && max:5"`
	Quantity int    `validate:"required && min:1"`
}

type elemOrder struct {
	Name  string     `validate:"required"`
	Lines []elemLine `validate:"required && min:1"`
	Zebra string     `validate:"required"`
}

var raceEnabled bool

func fieldNames(t *testing.T, err error) []string {
	t.Helper()
	failures, ok := AsErrors(err)
	if !ok {
		t.Fatalf("want *Errors, got %v", err)
	}
	var names []string
	for _, item := range failures.Items() {
		names = append(names, item.Field)
	}
	return names
}

func TestElementsOfSliceAreValidated(t *testing.T) {
	v := MustNew(WithStrictRequired())
	order := elemOrder{
		Name:  "a",
		Lines: []elemLine{{SKU: "ok", Quantity: 1}, {SKU: "toolong", Quantity: 0}},
	}
	err := v.MustStruct(&order).Validate(context.Background())
	got := fieldNames(t, err)
	want := []string{"Lines[1].Quantity", "Lines[1].SKU", "Zebra"}
	if !slices.Equal(got, want) {
		t.Fatalf("fields = %v, want %v", got, want)
	}

	failures, _ := AsErrors(err)
	if msg := failures.OneFor("Lines[1].Quantity"); !strings.Contains(msg, "Lines[1].Quantity") {
		t.Errorf("message must name the element field, got %q", msg)
	}

	order.Lines[1] = elemLine{SKU: "b", Quantity: 2}
	order.Zebra = "z"
	if err := v.MustStruct(&order).Validate(context.Background()); err != nil {
		t.Fatalf("valid elements must pass: %v", err)
	}
}

func TestElementOrderFollowsContainer(t *testing.T) {
	v := MustNew(WithStrictRequired())
	type wrapper struct {
		Items []elemLine `validate:"max:1"`
	}
	err := v.MustStruct(wrapper{Items: []elemLine{{}, {SKU: "a", Quantity: 1}}}).Validate(context.Background())
	got := fieldNames(t, err)
	want := []string{"Items", "Items[0].Quantity", "Items[0].SKU"}
	if !slices.Equal(got, want) {
		t.Fatalf("fields = %v, want %v", got, want)
	}
}

func TestElementKinds(t *testing.T) {
	v := MustNew(WithStrictRequired())
	ctx := context.Background()

	t.Run("pointer elements and nil", func(t *testing.T) {
		type wrapper struct {
			Items []*elemLine
		}
		err := v.MustStruct(wrapper{Items: []*elemLine{{SKU: "a", Quantity: 1}, nil}}).Validate(ctx)
		want := []string{"Items[1].Quantity", "Items[1].SKU"}
		if got := fieldNames(t, err); !slices.Equal(got, want) {
			t.Fatalf("fields = %v, want %v", got, want)
		}
	})

	t.Run("array", func(t *testing.T) {
		type wrapper struct {
			Items [2]elemLine
		}
		err := v.MustStruct(wrapper{Items: [2]elemLine{{SKU: "a", Quantity: 1}, {SKU: "b"}}}).Validate(ctx)
		if got := fieldNames(t, err); !slices.Equal(got, []string{"Items[1].Quantity"}) {
			t.Fatalf("fields = %v", got)
		}
	})

	t.Run("map", func(t *testing.T) {
		type wrapper struct {
			Items map[string]elemLine
		}
		data := wrapper{Items: map[string]elemLine{"b": {SKU: "b"}, "a": {Quantity: 1}, "c": {SKU: "c", Quantity: 1}}}
		err := v.MustStruct(data).Validate(ctx)
		want := []string{"Items[a].SKU", "Items[b].Quantity"}
		if got := fieldNames(t, err); !slices.Equal(got, want) {
			t.Fatalf("fields = %v, want %v", got, want)
		}
	})

	t.Run("pointer to slice", func(t *testing.T) {
		type wrapper struct {
			Items *[]elemLine
		}
		items := []elemLine{{SKU: "a"}}
		err := v.MustStruct(wrapper{Items: &items}).Validate(ctx)
		if got := fieldNames(t, err); !slices.Equal(got, []string{"Items[0].Quantity"}) {
			t.Fatalf("fields = %v", got)
		}
		if err := v.MustStruct(wrapper{}).Validate(ctx); err != nil {
			t.Fatalf("nil collection must be skipped: %v", err)
		}
	})

	t.Run("embedded promotion", func(t *testing.T) {
		type base struct {
			Items []elemLine
		}
		type wrapper struct {
			base
		}
		err := v.MustStruct(wrapper{base{Items: []elemLine{{SKU: "a"}}}}).Validate(ctx)
		if got := fieldNames(t, err); !slices.Equal(got, []string{"Items[0].Quantity"}) {
			t.Fatalf("fields = %v", got)
		}
	})
}

func TestNestedElements(t *testing.T) {
	type address struct {
		City string `validate:"required"`
	}
	type shipment struct {
		Address address
		Lines   []elemLine
		Tags    []string `validate:"dive && alpha"`
	}
	type batch struct {
		Shipments []shipment
	}
	v := MustNew(WithStrictRequired())
	data := batch{Shipments: []shipment{
		{Address: address{City: "x"}, Lines: []elemLine{{SKU: "a", Quantity: 1}}},
		{Lines: []elemLine{{SKU: "a", Quantity: 1}, {SKU: "b"}}, Tags: []string{"ok", "n0"}},
	}}
	err := v.MustStruct(data).Validate(context.Background())
	want := []string{"Shipments[1].Address.City", "Shipments[1].Lines[1].Quantity", "Shipments[1].Tags[1]"}
	if got := fieldNames(t, err); !slices.Equal(got, want) {
		t.Fatalf("fields = %v, want %v", got, want)
	}
}

func TestElementsSkipped(t *testing.T) {
	v := MustNew(WithStrictRequired())
	ctx := context.Background()
	type opaque struct {
		_ int
	}
	type wrapper struct {
		Dash   []elemLine `validate:"-"`
		Times  []time.Time
		Opaque []opaque
		Any    []any
	}
	data := wrapper{
		Dash:   []elemLine{{}},
		Times:  []time.Time{{}},
		Opaque: []opaque{{}},
		Any:    []any{elemLine{}},
	}
	if err := v.MustStruct(data).Validate(ctx); err != nil {
		t.Fatalf("excluded and opaque elements must not be validated: %v", err)
	}
	if plan := v.getStructPlan(reflect.TypeOf(data)); len(plan.elems) != 0 {
		t.Fatalf("no element fields expected, got %v", plan.elems)
	}
}

func TestElementCrossFieldScope(t *testing.T) {
	type window struct {
		Min int
		Max int `validate:"gtfield:Min"`
	}
	type wrapper struct {
		Min     int
		Windows []window
	}
	v := MustNew()
	data := wrapper{Min: 100, Windows: []window{{Min: 1, Max: 2}, {Min: 5, Max: 3}}}
	err := v.MustStruct(data).Validate(context.Background())
	if got := fieldNames(t, err); !slices.Equal(got, []string{"Windows[1].Max"}) {
		t.Fatalf("cross-field rules must resolve inside the element, got %v", got)
	}
}

func TestElementsValidFastPath(t *testing.T) {
	v := MustNew(WithStrictRequired())
	ctx := context.Background()
	pass := elemOrder{Name: "a", Zebra: "z", Lines: []elemLine{{SKU: "a", Quantity: 1}, {SKU: "b", Quantity: 2}}}
	fail := elemOrder{Name: "a", Zebra: "z", Lines: []elemLine{{SKU: "a", Quantity: 1}, {SKU: "b"}}}
	if ok, err := v.Valid(ctx, pass); err != nil || !ok {
		t.Fatalf("Valid(pass) = %v, %v", ok, err)
	}
	if ok, err := v.Valid(ctx, fail); err != nil || ok {
		t.Fatalf("Valid(fail) = %v, %v", ok, err)
	}
	type mapped struct {
		Items map[string]elemLine
	}
	if ok, err := v.Valid(ctx, mapped{Items: map[string]elemLine{"a": {SKU: "a"}}}); err != nil || ok {
		t.Fatalf("Valid(map) = %v, %v", ok, err)
	}
	if raceEnabled {
		return
	}
	// pre-boxed, so only the engine is measured
	var boxedPass, boxedFail any = pass, fail
	for name, input := range map[string]any{"pass": boxedPass, "fail": boxedFail} {
		if a := testing.AllocsPerRun(200, func() { _, _ = v.Valid(ctx, input) }); a != 0 {
			t.Errorf("Valid(%s) over elements allocated %v times, want 0", name, a)
		}
	}
}

func TestElementsParallelMatchesSerial(t *testing.T) {
	data := elemOrder{Lines: []elemLine{{}, {SKU: "a", Quantity: 1}, {SKU: "toolong"}}}
	serial := fieldNames(t, MustNew(WithStrictRequired()).MustStruct(data).Validate(context.Background()))
	parallel := fieldNames(t, MustNew(WithStrictRequired(), WithParallel(1)).MustStruct(data).Validate(context.Background()))
	if !slices.Equal(serial, parallel) {
		t.Fatalf("parallel = %v, serial = %v", parallel, serial)
	}
	want := []string{"Lines[0].Quantity", "Lines[0].SKU", "Lines[2].Quantity", "Lines[2].SKU", "Name", "Zebra"}
	if !slices.Equal(serial, want) {
		t.Fatalf("fields = %v, want %v", serial, want)
	}
}

func TestElementsWithMutatedRules(t *testing.T) {
	v := MustNew(WithStrictRequired())
	vd := v.MustStruct(elemOrder{Name: "a", Zebra: "z", Lines: []elemLine{{SKU: "a"}}})
	if err := vd.AddRules("Name", "max:5"); err != nil {
		t.Fatal(err)
	}
	if got := fieldNames(t, vd.Validate(context.Background())); !slices.Equal(got, []string{"Lines[0].Quantity"}) {
		t.Fatalf("fields = %v", got)
	}
}

func TestElementRuleErrors(t *testing.T) {
	type bad struct {
		X string `validate:"no_such_rule"`
	}
	type wrapper struct {
		Items []bad
	}
	v := MustNew()
	_, err := v.Struct(wrapper{})
	var rulesErr *RulesError
	if !errors.As(err, &rulesErr) || rulesErr.Field != "Items[].X" {
		t.Fatalf("Struct must report the element tag, got %v", err)
	}
	if err := v.CheckType(reflect.TypeOf(wrapper{})); !errors.As(err, &rulesErr) || rulesErr.Field != "Items[].X" {
		t.Fatalf("CheckType must report the element tag, got %v", err)
	}
	if _, err := v.Valid(context.Background(), wrapper{}); !errors.Is(err, ErrInvalidRules) {
		t.Fatalf("Valid must report the element tag, got %v", err)
	}

	panicky := MustNew(WithRuleFunc("boom", func(*Field) bool { panic("boom") }, "boom"))
	type exploding struct {
		X string `validate:"boom"`
	}
	type holder struct {
		Items []exploding
	}
	err = panicky.MustStruct(holder{Items: []exploding{{X: "x"}}}).Validate(context.Background())
	var ruleErr *RuleError
	if !errors.As(err, &ruleErr) || ruleErr.Field != "Items[0].X" || !errors.Is(err, ErrRulePanic) {
		t.Fatalf("panic must surface as a RuleError on the element field, got %v", err)
	}
}

type elemNode struct {
	Name     string `validate:"required"`
	Children []*elemNode
	Siblings []elemNode
}

func TestCyclicElementsTerminate(t *testing.T) {
	v := MustNew(WithStrictRequired())
	ctx := context.Background()

	root := &elemNode{Name: "root"}
	root.Children = []*elemNode{root, {}}
	err := v.MustStruct(root).Validate(ctx)
	if got := fieldNames(t, err); !slices.Equal(got, []string{"Children[1].Name"}) {
		t.Fatalf("fields = %v", got)
	}
	if ok, err := v.Valid(ctx, root); err != nil || ok {
		t.Fatalf("Valid = %v, %v", ok, err)
	}

	self := make([]elemNode, 2)
	self[0] = elemNode{Name: "a", Siblings: self}
	tree := elemNode{Name: "t", Siblings: self}
	err = v.MustStruct(tree).Validate(ctx)
	if got := fieldNames(t, err); !slices.Equal(got, []string{"Siblings[1].Name"}) {
		t.Fatalf("fields = %v", got)
	}
}

func TestElementsBindUnaffected(t *testing.T) {
	v := MustNew(WithStrictRequired())
	in := elemOrder{Name: "a", Zebra: "z", Lines: []elemLine{{SKU: "a", Quantity: 1}}}
	var out elemOrder
	if err := v.MustStruct(in).ValidateAs(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Lines) != 1 || out.Lines[0] != in.Lines[0] {
		t.Fatalf("bound lines = %v", out.Lines)
	}
	bad := elemOrder{Name: "a", Zebra: "z", Lines: []elemLine{{SKU: "a"}}}
	out = elemOrder{}
	err := v.MustStruct(bad).ValidateAs(context.Background(), &out)
	if !errors.Is(err, ErrValidationFailed) || out.Lines != nil {
		t.Fatalf("ValidateAs must reject element failures without binding: %v, %v", err, out)
	}
}

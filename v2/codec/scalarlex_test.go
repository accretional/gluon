package codec

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// The test grammar is a miniature SQL-ish shape exercising the three ScalarLex
// paths: a singular custom-lexed leaf, a leaf whose matcher REJECTS a token
// (reserved word) so an optional field is skipped instead of swallowing it,
// and a repeated custom-lexed leaf with a separator.
//
//	Query     = ident , [ ident ] , [ "FROM" , ident ] ;   (col, alias, from)
//	Lit       = strlit ;
//	IdentList = ident , { "," , ident } ;

func scalarLexTestFile(t *testing.T) protoreflect.FileDescriptor {
	t.Helper()
	str := func(s string) *string { return &s }
	i32 := func(i int32) *int32 { return &i }
	lbl := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()
	rep := descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	msgKind := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum()
	strKind := descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()
	scalar := func(name string) *descriptorpb.DescriptorProto {
		return &descriptorpb.DescriptorProto{
			Name: str(name),
			Field: []*descriptorpb.FieldDescriptorProto{
				{Name: str("value"), Number: i32(1), Label: lbl, Type: strKind},
			},
		}
	}
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    str("codectest.proto"),
		Package: str("codectest"),
		Syntax:  str("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			scalar("Ident"),
			scalar("StrLit"),
			{Name: str("FromClause"), Field: []*descriptorpb.FieldDescriptorProto{
				{Name: str("table"), Number: i32(1), Label: lbl, Type: msgKind, TypeName: str(".codectest.Ident")},
			}},
			{Name: str("Query"), Field: []*descriptorpb.FieldDescriptorProto{
				{Name: str("col"), Number: i32(1), Label: lbl, Type: msgKind, TypeName: str(".codectest.Ident")},
				{Name: str("alias"), Number: i32(2), Label: lbl, Type: msgKind, TypeName: str(".codectest.Ident")},
				{Name: str("from"), Number: i32(3), Label: lbl, Type: msgKind, TypeName: str(".codectest.FromClause")},
			}},
			{Name: str("Lit"), Field: []*descriptorpb.FieldDescriptorProto{
				{Name: str("s"), Number: i32(1), Label: lbl, Type: msgKind, TypeName: str(".codectest.StrLit")},
			}},
			{Name: str("IdentList"), Field: []*descriptorpb.FieldDescriptorProto{
				{Name: str("ids"), Number: i32(1), Label: rep, Type: msgKind, TypeName: str(".codectest.Ident")},
			}},
		},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatalf("protodesc.NewFile: %v", err)
	}
	return fd
}

// identLex lexes a letter/underscore run, refusing the reserved word FROM.
func identLex(input string, pos int) (string, int) {
	i := pos
	for i < len(input) && (input[i] == '_' ||
		(input[i] >= 'a' && input[i] <= 'z') || (input[i] >= 'A' && input[i] <= 'Z')) {
		i++
	}
	if i == pos || input[pos:i] == "FROM" {
		return "", pos
	}
	return input[pos:i], i
}

// strLex lexes a single-quoted literal with SQL '' doubling, quotes included.
func strLex(input string, pos int) (string, int) {
	if pos >= len(input) || input[pos] != '\'' {
		return "", pos
	}
	for i := pos + 1; i < len(input); i++ {
		if input[i] != '\'' {
			continue
		}
		if i+1 < len(input) && input[i+1] == '\'' {
			i++
			continue
		}
		return input[pos : i+1], i + 1
	}
	return "", pos
}

func scalarLexRegistry(t *testing.T) *Registry {
	t.Helper()
	fd := scalarLexTestFile(t)
	for i := 0; i < fd.Messages().Len(); i++ {
		md := fd.Messages().Get(i)
		if _, err := protoregistry.GlobalTypes.FindMessageByName(md.FullName()); err == nil {
			continue // registered by an earlier test in this binary
		}
		if err := protoregistry.GlobalTypes.RegisterMessage(dynamicpb.NewMessageType(md)); err != nil {
			t.Fatalf("RegisterMessage(%s): %v", md.FullName(), err)
		}
	}
	reg := NewRegistry()
	reg.Register(&Grammar{
		Package:   "codectest",
		Prefix:    map[string][]string{".codectest.FromClause": {"FROM"}},
		Separator: map[string]string{".codectest.IdentList.ids": ","},
		Required: map[string]bool{
			".codectest.Query.col":        true,
			".codectest.FromClause.table": true,
		},
		ScalarLex: map[string]TokenMatchFunc{
			".codectest.Ident":  identLex,
			".codectest.StrLit": strLex,
		},
		SmartSpacing:  true,
		NoSpaceBefore: map[string]bool{",": true},
	})
	return reg
}

// leafValue digs value out of a (possibly nested) message by field path.
func leafValue(t *testing.T, m proto.Message, path string) string {
	t.Helper()
	cur := m.ProtoReflect()
	parts := strings.Split(path, ".")
	for i, p := range parts {
		fd := cur.Descriptor().Fields().ByName(protoreflect.Name(p))
		if fd == nil {
			t.Fatalf("no field %q on %s", p, cur.Descriptor().FullName())
		}
		if !cur.Has(fd) {
			return ""
		}
		if i == len(parts)-1 && fd.Kind() == protoreflect.StringKind {
			return cur.Get(fd).String()
		}
		cur = cur.Get(fd).Message()
	}
	return ""
}

func TestScalarLex_ReservedWordNotSwallowedByOptional(t *testing.T) {
	reg := scalarLexRegistry(t)
	msg, err := Parse(reg, "a FROM t", "codectest.Query")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := leafValue(t, msg, "col.value"); got != "a" {
		t.Errorf("col = %q, want a", got)
	}
	if got := leafValue(t, msg, "alias.value"); got != "" {
		t.Errorf("alias = %q, want unset (FROM must not be swallowed)", got)
	}
	if got := leafValue(t, msg, "from.table.value"); got != "t" {
		t.Errorf("from.table = %q, want t", got)
	}
}

func TestScalarLex_OptionalFilledWhenNotReserved(t *testing.T) {
	reg := scalarLexRegistry(t)
	msg, err := Parse(reg, "a b FROM t", "codectest.Query")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := leafValue(t, msg, "alias.value"); got != "b" {
		t.Errorf("alias = %q, want b", got)
	}
}

func TestScalarLex_QuoteDoubling(t *testing.T) {
	reg := scalarLexRegistry(t)
	msg, err := Parse(reg, "'it''s'", "codectest.Lit")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := leafValue(t, msg, "s.value"); got != "'it''s'" {
		t.Errorf("s = %q, want 'it''s' with quotes and doubling intact", got)
	}
	if _, err := Parse(reg, "'unterminated", "codectest.Lit"); err == nil {
		t.Error("unterminated literal parsed; want error")
	}
}

func TestScalarLex_RepeatedWithSeparator(t *testing.T) {
	reg := scalarLexRegistry(t)
	msg, err := Parse(reg, "a, b, c", "codectest.IdentList")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	list := msg.ProtoReflect().Get(msg.ProtoReflect().Descriptor().Fields().ByName("ids")).List()
	var got []string
	for i := 0; i < list.Len(); i++ {
		vfd := list.Get(i).Message().Descriptor().Fields().ByName("value")
		got = append(got, list.Get(i).Message().Get(vfd).String())
	}
	if strings.Join(got, "|") != "a|b|c" {
		t.Errorf("ids = %v, want [a b c]", got)
	}
	if _, err := Parse(reg, "a, FROM", "codectest.IdentList"); err == nil {
		t.Error("reserved word as list element parsed; want error")
	}
}

func TestKeywordBoundary_PrefixMustNotEnterLongerWord(t *testing.T) {
	reg := scalarLexRegistry(t)
	g := reg.forPackage("codectest")
	g.KeywordBoundary = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_"
	defer func() { g.KeywordBoundary = "" }()
	// The FROM prefix must not match the first four bytes of FROMAGE and
	// leave "AGE" to be captured as the table name.
	if _, err := Parse(reg, "FROMAGE", "codectest.FromClause"); err == nil {
		t.Fatal("Parse accepted FROMAGE as FROM + AGE; want failure")
	}
	// Sanity: a real FROM, with and without space-separated table, still works.
	msg, err := Parse(reg, "FROM t", "codectest.FromClause")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := leafValue(t, msg, "table.value"); got != "t" {
		t.Errorf("table = %q, want t", got)
	}
}

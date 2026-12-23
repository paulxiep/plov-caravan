package caravan.rpc.generator;

import caravan.rpc.description.DeclaredError;
import caravan.rpc.description.Description;
import caravan.rpc.description.Method;
import caravan.rpc.description.NamedType;
import caravan.rpc.description.Param;
import caravan.rpc.description.ReadDescription;
import caravan.rpc.description.ScalarKind;
import caravan.rpc.description.Type;
import caravan.rpc.json.JsonValue;
import caravan.rpc.internal.json.NumberText;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;

/**
 * The text of the one Java file generated from a description.
 *
 * <p>The file holds one public interface, the caller view, and nested in it everything else: the
 * provider interface, the blocking view, a record of arguments and one of input for each method,
 * the named types, the declared errors, the typed handle {@code WAGON}, and the plumbing as private
 * interface methods. It imports nothing: every type of the JDK and the runtime is written in full,
 * from {@code java.} or {@code caravan.}, which no field or parameter is named (they take {@code _}).
 *
 * <p>The file never writes the interface's own name inside a nested type, and never as the
 * qualifier of an expression: the plumbing is called by its simple name, through lambdas. A nested
 * type is written by its simple name, which is in scope in every nested body and can be shadowed
 * only by a member type its own supertypes bring in ({@code Enum.EnumDesc} in an enum; {@code
 * Record}, {@code Object} and the runtime's error classes bring none) or obscured, where it
 * qualifies an expression (an enum constant in a default, {@code <Method>Input::$default$…}), only
 * by a variable of the same name: fields and parameters begin in lower case, and the one field in
 * scope that does not is {@code WAGON}. {@code EnumDesc} and {@code WAGON} are reserved nested names
 * ({@link NestedNames#TAKEN}), so no name a description holds, nor the interface's, can change what
 * a name in the file means.
 *
 * <p>The text depends on the description's bytes, its path from the file, the package and the
 * binding alone: no clock, environment or iteration order reaches it, so generating twice gives
 * the same bytes. Lines end in LF.
 */
final class JavaFile {
  /**
   * What a file is generated for: the package, whether it is a caller binding, the description's
   * path from the file, and the name of the directory the file is written in, which decides whether
   * the first line states the package ({@link Header#firstLine}).
   */
  record Options(String packageName, boolean caller, String path, String directoryName) {
    /** Options for a file in a directory named as its package. */
    Options(String packageName, boolean caller, String path) {
      this(packageName, caller, path, packageName);
    }
  }

  private final Description d;
  private final String digest;
  private final String text;
  private final Options options;
  private final NestedNames.Assigned names;
  private final String self;
  private final StringBuilder out = new StringBuilder();

  private JavaFile(ReadDescription read, byte[] bytes, Options options, NestedNames rule) {
    this.d = read.description();
    this.digest = read.digest();
    this.text = new String(bytes, StandardCharsets.UTF_8);
    this.options = options;
    this.self = d.name();
    this.names = rule.assign(d);
  }

  /** The file for {@code read}, whose bytes are {@code bytes}, by the generator's names rule. */
  static String write(ReadDescription read, byte[] bytes, Options options) {
    return write(read, bytes, options, NestedNames.RESERVED);
  }

  /**
   * The file for {@code read} by the nested-names rule {@code rule}.
   *
   * @throws Refusal when the description holds what one Java file cannot, naming the type
   */
  static String write(ReadDescription read, byte[] bytes, Options options, NestedNames rule) {
    JavaFile file = new JavaFile(read, bytes, options, rule);
    file.checkLimits();
    file.emit();
    return file.out.toString();
  }

  // ----- limits -----

  private void checkLimits() {
    if (self.codePointCount(0, self.length()) > Limits.INTERFACE_NAME_LENGTH) {
      throw new Refusal("the interface name is longer than " + Limits.INTERFACE_NAME_LENGTH + " characters; the wagon list accepts at most "
          + Limits.INTERFACE_NAME_LENGTH);
    }
    if (d.methods().size() > Limits.METHODS) {
      throw new Refusal(self + " has " + d.methods().size() + " methods; one generated file holds at most " + Limits.METHODS);
    }
    int types = d.errors().size() + d.types().size();
    if (types > Limits.TYPES) {
      throw new Refusal(self + " has " + types + " declared errors and named types; one generated file holds at most " + Limits.TYPES);
    }
    // The interface's own class and the anonymous classes of its views ($1, $2).
    int interfaceName = JavaText.modifiedLength(internal(self + "$" + Integer.MAX_VALUE));
    if (interfaceName > JavaText.CONSTANT_BYTES) {
      throw new Refusal("the package " + shown(options.packageName()) + " and the interface name make class names of " + interfaceName
          + " bytes; one class-file constant holds at most " + JavaText.CONSTANT_BYTES);
    }
    Map<String, String> folded = new HashMap<>();
    for (Map.Entry<String, String> entry : names.all().entrySet()) {
      String nested = entry.getValue();
      int fileName = (self + "$" + nested + ".class").getBytes(StandardCharsets.UTF_8).length;
      if (fileName > Limits.CLASS_FILE_NAME_BYTES) {
        throw new Refusal(describe(entry.getKey()) + ": its class file name " + self + "$" + nested.substring(0, Math.min(16, nested.length())) + "….class is " + fileName
            + " bytes; a file name holds at most " + Limits.CLASS_FILE_NAME_BYTES);
      }
      int className = JavaText.modifiedLength(internal(self + "$" + nested));
      if (className > JavaText.CONSTANT_BYTES) {
        throw new Refusal(describe(entry.getKey()) + ": with the package, its class name is " + className + " bytes; one class-file constant holds at most "
            + JavaText.CONSTANT_BYTES);
      }
      String other = folded.put(nested.toLowerCase(Locale.ROOT), entry.getKey());
      if (other != null) {
        throw new Refusal(Refusal.Reason.NAMES_DIFFER_ONLY_BY_CASE, describe(other) + " and " + describe(entry.getKey()) + " have Java names that differ only by case, whose class files a file"
            + " system that ignores case takes for one");
      }
    }
    for (Method method : d.methods()) {
      componentLimits("the arguments of method " + method.name(), method.params().stream().map(p -> new Slot(p.name(), p.schema())).toList());
      int total = 0;
      for (Param param : method.params()) {
        if (param.hasDefault()) {
          int nodes = nodes(param.defaultValue().get(), param.schema());
          if (nodes > Limits.DEFAULT_NODES) {
            throw new Refusal("the default of parameter " + param.name() + " of method " + method.name() + " holds " + nodes
                + " values; one default is built by one Java method, which holds at most " + Limits.DEFAULT_NODES);
          }
          total += nodes;
        }
      }
      if (total > Limits.METHOD_DEFAULT_NODES) {
        throw new Refusal("the defaults of method " + method.name() + " hold " + total + " values; one method's defaults hold at most "
            + Limits.METHOD_DEFAULT_NODES);
      }
    }
    for (Map.Entry<String, NamedType> entry : d.types().entrySet()) {
      if (entry.getValue() instanceof NamedType.Struct) {
        componentLimits("the named type " + entry.getKey(),
            ((NamedType.Struct) entry.getValue()).fields().stream().map(f -> new Slot(f.name(), f.schema())).toList());
      } else {
        int units = 0;
        for (String value : ((NamedType.Enumeration) entry.getValue()).values()) {
          units += JavaText.pieceCount(value);
          if (JavaNames.enumConstant(value).length() > Limits.NAME_BYTES) {
            throw new Refusal("the named type " + entry.getKey() + " has a value whose constant name is longer than " + Limits.NAME_BYTES + " characters");
          }
        }
        if (units > Limits.ENUM_UNITS) {
          throw new Refusal("the named type " + entry.getKey() + " is an enum of " + units + " values (a long value counts once for each "
              + JavaText.PIECE_BYTES + " bytes); one Java enum holds at most " + Limits.ENUM_UNITS);
        }
      }
    }
  }

  private static String describe(String key) {
    return key.startsWith("helper ") ? "the generated " + key.substring(7) : "the type " + key;
  }

  private record Slot(String wire, Type type) {}

  private void componentLimits(String what, List<Slot> slots) {
    int count = 0;
    int names = 0;
    for (Slot slot : slots) {
      boolean wide = slot.type() instanceof Type.Scalar && !slot.type().nullable()
          && (((Type.Scalar) slot.type()).kind() == ScalarKind.INTEGER || ((Type.Scalar) slot.type()).kind() == ScalarKind.NUMBER);
      count += wide ? 2 : 1;
      names += JavaNames.member(slot.wire()).length() + 1;
    }
    if (count > Limits.RECORD_SLOTS) {
      throw new Refusal(what + " take " + count + " parameter slots in a Java record (a long or double takes two); a record takes at most "
          + Limits.RECORD_SLOTS);
    }
    if (names > Limits.NAME_BYTES) {
      throw new Refusal(what + " have names of " + names + " bytes together; a record's component names hold at most " + Limits.NAME_BYTES);
    }
  }

  /** How many values a default holds: every JSON value, and a long text once for each piece it is written in. */
  private int nodes(JsonValue value, Type type) {
    if (value instanceof JsonValue.StringValue) {
      return JavaText.pieceCount(((JsonValue.StringValue) value).value());
    }
    int count = 1;
    if (value instanceof JsonValue.ArrayValue) {
      Type items = ((Type.ListOf) type).items();
      for (JsonValue item : ((JsonValue.ArrayValue) value).items()) {
        count += nodes(item, items);
      }
    } else if (value instanceof JsonValue.ObjectValue) {
      Map<String, JsonValue> members = ((JsonValue.ObjectValue) value).members();
      if (type instanceof Type.MapOf) {
        for (Map.Entry<String, JsonValue> member : members.entrySet()) {
          count += JavaText.pieceCount(member.getKey()) + nodes(member.getValue(), ((Type.MapOf) type).values());
        }
      } else {
        NamedType.Struct struct = (NamedType.Struct) d.types().get(((Type.Ref) type).name());
        for (NamedType.Field field : struct.fields()) {
          JsonValue member = members.get(field.name());
          count += member == null ? 1 : nodes(member, field.schema());
        }
      }
    }
    return count;
  }

  // ----- types -----

  /**
   * A Java type as the file writes it, with the descriptor and generic signature the class file
   * gives it. The three are made together, by {@link #java} and the constants below, so what the
   * generator budgets is what javac writes.
   */
  record JType(String source, String descriptor, String signature) {
    /** A class type with no type arguments: {@code name} in source, {@code internal} its internal name. */
    static JType of(String name, String internal) {
      return new JType(name, "L" + internal + ";", "L" + internal + ";");
    }

    /** The generic class {@code name} (internal name {@code internal}) applied to {@code argument}. */
    static JType generic(String name, String internal, JType argument) {
      return new JType(name + "<" + argument.source() + ">", "L" + internal + ";", "L" + internal + "<" + argument.signature() + ">;");
    }
  }

  private static final JType STRING = JType.of("java.lang.String", "java/lang/String");
  private static final JType CONTEXT = JType.of("caravan.rpc.CallContext", "caravan/rpc/CallContext");
  private static final JType VOID_BOXED = JType.of("java.lang.Void", "java/lang/Void");
  private static final JType VOID = new JType("void", "V", "V");

  private static JType primitive(String name, String descriptor) {
    return new JType(name, descriptor, descriptor);
  }

  /** The Java type of {@code type}: a primitive when it is a scalar that is not nullable and {@code boxed} is false. */
  private JType java(Type type, boolean boxed) {
    if (type instanceof Type.Scalar) {
      Type.Scalar scalar = (Type.Scalar) type;
      boolean box = boxed || scalar.nullable();
      switch (scalar.kind()) {
        case BOOLEAN:
          return box ? JType.of("java.lang.Boolean", "java/lang/Boolean") : primitive("boolean", "Z");
        case INTEGER:
          return box ? JType.of("java.lang.Long", "java/lang/Long") : primitive("long", "J");
        case NUMBER:
          return box ? JType.of("java.lang.Double", "java/lang/Double") : primitive("double", "D");
        case STRING:
          return STRING;
        case BYTES:
          return primitive("byte[]", "[B");
        default:
          throw new IllegalStateException(scalar.kind().toString());
      }
    }
    if (type instanceof Type.ListOf) {
      return JType.generic("java.util.List", "java/util/List", java(((Type.ListOf) type).items(), true));
    }
    if (type instanceof Type.MapOf) {
      JType values = java(((Type.MapOf) type).values(), true);
      return new JType("java.util.Map<java.lang.String, " + values.source() + ">", "Ljava/util/Map;",
          "Ljava/util/Map<" + STRING.signature() + values.signature() + ">;");
    }
    return nested(names.type(((Type.Ref) type).name()));
  }

  /** The nested type {@code simple}, written by its simple name; its internal name holds the package and the interface. */
  private JType nested(String simple) {
    return JType.of(simple, internal(self + "$" + simple));
  }

  /** The internal name of the class {@code binary} (the interface, or {@code Interface$Nested}) in the file's package. */
  private String internal(String binary) {
    String pkg = options.packageName();
    return pkg.isEmpty() ? binary : pkg.replace('.', '/') + "/" + binary;
  }

  private String type(Type type, boolean boxed) {
    return java(type, boxed).source();
  }

  /**
   * Checks that the class file can hold the member {@code name} of {@code owner}, taking {@code
   * params} and returning {@code result} ({@link #VOID} for a constructor): its name within {@link
   * Limits#NAME_BYTES}, which leaves room for the names javac makes from it ({@code lambda$name$0}),
   * and its descriptor and generic signature within one constant. Every method and constructor the
   * file declares, in a nested type or in the interface, goes through here as it is written.
   *
   * @throws Refusal naming {@code owner} and the member
   */
  private void declare(String owner, String name, JType result, List<JType> params) {
    int nameBytes = JavaText.modifiedLength(name);
    if (nameBytes > Limits.NAME_BYTES) {
      throw new Refusal(owner + ": the Java name of a member would be " + nameBytes + " bytes; a member's name holds at most " + Limits.NAME_BYTES);
    }
    StringBuilder descriptor = new StringBuilder("(");
    StringBuilder signature = new StringBuilder("(");
    for (JType param : params) {
      descriptor.append(param.descriptor());
      signature.append(param.signature());
    }
    descriptor.append(')').append(result.descriptor());
    signature.append(')').append(result.signature());
    String member = name.equals("<init>") ? "its constructor" : "its member " + shown(name);
    int bytes = JavaText.modifiedLength(descriptor.toString());
    if (bytes > JavaText.CONSTANT_BYTES) {
      throw new Refusal(owner + ": " + member + " would have a JVM descriptor of " + bytes + " bytes; one class-file constant holds at most "
          + JavaText.CONSTANT_BYTES);
    }
    bytes = JavaText.modifiedLength(signature.toString());
    if (bytes > JavaText.CONSTANT_BYTES) {
      throw new Refusal(owner + ": " + member + " would have a generic signature of " + bytes + " bytes; one class-file constant holds at most "
          + JavaText.CONSTANT_BYTES);
    }
  }

  /** {@code name} as a message shows it: whole up to 80 characters, otherwise its start. */
  private static String shown(String name) {
    return name.length() <= 80 ? name : name.substring(0, 80) + "… (" + name.length() + " characters)";
  }

  /** A text of the body, as an expression: the one way the file writes a string (see {@link JavaText}). */
  private static String str(String text) {
    return JavaText.expression(text);
  }

  private static boolean primitive(Type type) {
    return type instanceof Type.Scalar && !type.nullable() && ((Type.Scalar) type).kind() != ScalarKind.STRING
        && ((Type.Scalar) type).kind() != ScalarKind.BYTES;
  }

  private static boolean bytes(Type type) {
    return type instanceof Type.Scalar && ((Type.Scalar) type).kind() == ScalarKind.BYTES;
  }

  /** The type a method's future and stage carry: the result boxed, or {@code java.lang.Void}. */
  private JType resultBoxed(Method method) {
    return method.result().map(t -> java(t, true)).orElse(VOID_BOXED);
  }

  /** A method's result as the blocking view returns it: unboxed, or {@code void}. */
  private JType resultPlain(Method method) {
    return method.result().map(t -> java(t, false)).orElse(VOID);
  }

  private static JType future(JType result) {
    return JType.generic("java.util.concurrent.CompletableFuture", "java/util/concurrent/CompletableFuture", result);
  }

  private static JType stage(JType result) {
    return JType.generic("java.util.concurrent.CompletionStage", "java/util/concurrent/CompletionStage", result);
  }

  // ----- the file -----

  private void line(String text) {
    out.append(text).append('\n');
  }

  private void emit() {
    Header header = new Header(options.caller(), options.packageName(), options.directoryName(), options.path(), self);
    line(header.firstLine());
    line(header.packageLine());
    line("");
    line("@caravan.rpc.generated." + (header.caller() ? "Caller" : "Wagon") + "({" + JavaText.headLiteral("java") + ", " + JavaText.headLiteral(header.path()) + ", "
        + JavaText.headLiteral(header.interfaceName()) + ", " + JavaText.headLiteral(d.version()) + ", " + JavaText.headLiteral(digest) + "})");
    line("public interface " + self + " {");
    for (Method method : d.methods()) {
      line("  /** Calls {@code " + method.name() + "}. */");
      declare("method " + method.name(), JavaNames.method(method.name()), future(resultBoxed(method)), List.of(CONTEXT, nested(names.args(method.name()))));
      line("  " + future(resultBoxed(method)).source() + " " + JavaNames.method(method.name())
          + "(caravan.rpc.CallContext ctx, " + names.args(method.name()) + " args);");
      line("");
    }
    if (options.caller()) {
      line("  /** The typed handle of {@code " + self + "} for a caller: make clients from it. */");
      line("  caravan.rpc.Caller<" + self + ", " + names.blocking() + "> WAGON = $wagon();");
    } else {
      line("  /** The typed handle of {@code " + self + "}: provide a {@link " + names.provider() + "} with it, and make clients from it. */");
      line("  caravan.rpc.Wagon<" + self + ", " + names.provider() + ", " + names.blocking() + "> WAGON = $wagon();");
      line("");
      provider();
    }
    line("");
    blocking();
    for (Method method : d.methods()) {
      line("");
      args(method);
      if (!options.caller()) {
        line("");
        input(method);
      }
    }
    for (Map.Entry<String, NamedType> entry : d.types().entrySet()) {
      line("");
      if (entry.getValue() instanceof NamedType.Struct) {
        struct(entry.getKey(), (NamedType.Struct) entry.getValue());
      } else {
        enumeration(entry.getKey(), (NamedType.Enumeration) entry.getValue());
      }
    }
    for (Map.Entry<String, DeclaredError> entry : d.errors().entrySet()) {
      line("");
      error(entry.getKey(), entry.getValue());
    }
    line("");
    handle();
    line("");
    description();
    line("");
    callerView();
    line("");
    blockingView();
    if (!options.caller()) {
      for (Method method : d.methods()) {
        line("");
        local(method);
      }
    }
    line("}");
  }

  private void provider() {
    line("  /** What a provider of {@code " + self + "} implements: each method receives its input with every default applied. */");
    line("  interface " + names.provider() + " {");
    boolean first = true;
    for (Method method : d.methods()) {
      if (!first) {
        line("");
      }
      first = false;
      declare("the provider's method " + method.name(), JavaNames.method(method.name()), stage(resultBoxed(method)), List.of(CONTEXT, nested(names.input(method.name()))));
      line("    " + stage(resultBoxed(method)).source() + " " + JavaNames.method(method.name())
          + "(caravan.rpc.CallContext ctx, " + names.input(method.name()) + " args);");
    }
    line("  }");
  }

  private void blocking() {
    line("  /** The caller view that waits: each method blocks until its call ends, and throws the call's error. */");
    line("  interface " + names.blocking() + " {");
    boolean first = true;
    for (Method method : d.methods()) {
      if (!first) {
        line("");
      }
      first = false;
      String result = resultPlain(method).source();
      StringBuilder throwsClause = new StringBuilder();
      for (String error : method.errors()) {
        throwsClause.append(throwsClause.length() == 0 ? " throws " : ", ").append(names.type(error));
      }
      declare("the blocking view's method " + method.name(), JavaNames.method(method.name()), resultPlain(method), List.of(CONTEXT, nested(names.args(method.name()))));
      line("    " + result + " " + JavaNames.method(method.name()) + "(caravan.rpc.CallContext ctx, " + names.args(method.name()) + " args)"
          + throwsClause + ";");
    }
    line("  }");
  }

  // ----- records -----

  private enum Check {
    NONE,
    NON_NULL,
    OPTIONAL,
    OPTIONAL_NOT_NULL
  }

  /** One record component: its Java name, wire name, Java type, the check its constructor makes, and how it compares. */
  private record Component(String name, String wire, JType java, Check check, boolean primitive, boolean isDouble, boolean bytes) {
    String type() {
      return java.source();
    }
  }

  private Component plain(String wire, Type type) {
    boolean primitive = primitive(type);
    Check check = primitive || type.nullable() ? Check.NONE : Check.NON_NULL;
    boolean isDouble = primitive && ((Type.Scalar) type).kind() == ScalarKind.NUMBER;
    return new Component(JavaNames.member(wire), wire, java(type, false), check, primitive, isDouble, bytes(type));
  }

  private void args(Method method) {
    String record = names.args(method.name());
    List<Component> components = new ArrayList<>();
    for (Param param : method.params()) {
      if (param.hasDefault()) {
        components.add(new Component(JavaNames.member(param.name()), param.name(), JType.generic("caravan.rpc.Opt", "caravan/rpc/Opt", java(param.schema(), true)),
            param.schema().nullable() ? Check.OPTIONAL : Check.OPTIONAL_NOT_NULL, false, false, false));
      } else {
        components.add(plain(param.name(), param.schema()));
      }
    }
    String owner = "the arguments of method " + method.name();
    List<String> members = new ArrayList<>();
    String qualified = record;
    StringBuilder of = new StringBuilder("    /** The arguments given with every parameter that has a default left out. */\n");
    of.append("    public static ").append(qualified).append(" of(");
    StringBuilder ofArgs = new StringBuilder();
    List<JType> ofParams = new ArrayList<>();
    boolean firstParam = true;
    for (int i = 0; i < method.params().size(); i++) {
      Param param = method.params().get(i);
      Component c = components.get(i);
      if (!param.hasDefault()) {
        of.append(firstParam ? "" : ", ").append(c.type()).append(' ').append(c.name());
        ofParams.add(c.java());
        firstParam = false;
      }
      ofArgs.append(i == 0 ? "" : ", ").append(param.hasDefault() ? "caravan.rpc.Opt.absent()" : c.name());
    }
    declare(owner, "of", nested(record), ofParams);
    of.append(") {\n      return new ").append(qualified).append('(').append(ofArgs).append(");\n    }");
    members.add(of.toString());
    for (int i = 0; i < method.params().size(); i++) {
      Param param = method.params().get(i);
      Component c = components.get(i);
      JType value = param.hasDefault() ? java(param.schema(), !primitive(param.schema())) : c.java();
      String valueType = value.source();
      String given = param.hasDefault() ? "caravan.rpc.Opt.of(" + c.name() + ")" : c.name();
      declare(owner, "with" + capitalize(c.name()), nested(record), List.of(value));
      StringBuilder with = new StringBuilder();
      with.append("    /** These arguments with {@code ").append(param.name()).append("} given. */\n");
      with.append("    public ").append(qualified).append(" with").append(capitalize(c.name())).append('(').append(valueType).append(' ')
          .append(c.name()).append(") {\n      return new ").append(qualified).append('(');
      for (int j = 0; j < components.size(); j++) {
        with.append(j == 0 ? "" : ", ").append(j == i ? given : components.get(j).name());
      }
      with.append(");\n    }");
      members.add(with.toString());
    }
    line("  /** The arguments of {@code " + method.name() + "}, as a caller gives them: {@code of} the required ones, then a {@code with} method for each other. */");
    record(owner, record, components, members);
  }

  private static String capitalize(String name) {
    return Character.toUpperCase(name.charAt(0)) + name.substring(1);
  }

  private void input(Method method) {
    String record = names.input(method.name());
    List<Component> components = new ArrayList<>();
    List<String> members = new ArrayList<>();
    String owner = "the input of method " + method.name();
    for (Param param : method.params()) {
      components.add(plain(param.name(), param.schema()));
      if (param.hasDefault()) {
        declare(owner, "$default$" + JavaNames.member(param.name()), java(param.schema(), false), List.of());
        members.add("    private static " + type(param.schema(), false) + " $default$" + JavaNames.member(param.name()) + "() {\n      return "
            + value(param.defaultValue().get(), param.schema()) + ";\n    }");
      }
    }
    line("  /** The input of {@code " + method.name() + "}, as a provider receives it: every default applied. */");
    record(owner, record, components, members);
  }

  private void struct(String name, NamedType.Struct struct) {
    List<Component> components = new ArrayList<>();
    for (NamedType.Field field : struct.fields()) {
      components.add(plain(field.name(), field.schema()));
    }
    line("  /** The struct {@code " + name + "}. */");
    record("the named type " + name, names.type(name), components, List.of());
  }

  private void record(String owner, String record, List<Component> components, List<String> members) {
    StringBuilder header = new StringBuilder("  record ").append(record).append('(');
    List<JType> params = new ArrayList<>();
    for (int i = 0; i < components.size(); i++) {
      Component c = components.get(i);
      header.append(i == 0 ? "" : ", ").append(c.type()).append(' ').append(c.name());
      params.add(c.java());
      // The accessor; the field takes the same name and the type alone.
      declare(owner, c.name(), c.java(), List.of());
    }
    // The canonical constructor, which takes every component: the longest descriptor a record has.
    declare(owner, "<init>", VOID, params);
    line(header.append(") {").toString());
    boolean any = false;
    List<String> checks = new ArrayList<>();
    for (Component c : components) {
      String wire = str(c.wire());
      switch (c.check()) {
        case NON_NULL:
          checks.add("      java.util.Objects.requireNonNull(" + c.name() + ", " + wire + ");");
          break;
        case OPTIONAL:
          checks.add("      caravan.rpc.generated.Plumbing.optional(" + c.name() + ", " + wire + ", true);");
          break;
        case OPTIONAL_NOT_NULL:
          checks.add("      caravan.rpc.generated.Plumbing.optional(" + c.name() + ", " + wire + ", false);");
          break;
        default:
          break;
      }
    }
    if (!checks.isEmpty()) {
      line("    public " + record + " {");
      checks.forEach(this::line);
      line("    }");
      any = true;
    }
    for (String member : members) {
      if (any) {
        line("");
      }
      line(member);
      any = true;
    }
    if (components.stream().anyMatch(Component::bytes)) {
      if (any) {
        line("");
      }
      objectMethods(record, components);
    }
    line("  }");
  }

  /** equals, hashCode and toString for a record holding a byte array, compared by its contents. */
  private void objectMethods(String record, List<Component> components) {
    line("    @java.lang.Override");
    line("    public boolean equals(java.lang.Object $o) {");
    line("      if (!($o instanceof " + record + ")) {");
    line("        return false;");
    line("      }");
    line("      " + record + " $t = (" + record + ") $o;");
    StringBuilder equal = new StringBuilder("      return ");
    for (Component c : components) {
      String n = c.name();
      equal.append(c == components.get(0) ? "" : "\n          && ");
      if (c.bytes()) {
        equal.append("java.util.Arrays.equals(").append(n).append(", $t.").append(n).append(')');
      } else if (c.isDouble()) {
        equal.append("java.lang.Double.compare(").append(n).append(", $t.").append(n).append(") == 0");
      } else if (c.primitive()) {
        equal.append(n).append(" == $t.").append(n);
      } else {
        equal.append("java.util.Objects.equals(").append(n).append(", $t.").append(n).append(')');
      }
    }
    line(equal.append(';').toString());
    line("    }");
    line("");
    line("    @java.lang.Override");
    line("    public int hashCode() {");
    StringBuilder hash = new StringBuilder("      return java.util.Objects.hash(");
    for (int i = 0; i < components.size(); i++) {
      Component c = components.get(i);
      hash.append(i == 0 ? "" : ", ").append(c.bytes() ? "java.util.Arrays.hashCode(" + c.name() + ")" : c.name());
    }
    line(hash.append(");").toString());
    line("    }");
    line("");
    line("    @java.lang.Override");
    line("    public java.lang.String toString() {");
    StringBuilder string = new StringBuilder("      return " + str(record + "["));
    for (int i = 0; i < components.size(); i++) {
      Component c = components.get(i);
      string.append(" + ").append(str((i == 0 ? "" : ", ") + c.name() + "=")).append(" + ")
          .append(c.bytes() ? "java.util.Arrays.toString(" + c.name() + ")" : c.name());
    }
    line(string.append(" + ").append(str("]")).append(";").toString());
    line("    }");
  }

  // ----- enums and errors -----

  private void enumeration(String name, NamedType.Enumeration enumeration) {
    String java = names.type(name);
    line("  /** The enum {@code " + name + "}: each constant keeps its value on the wire. */");
    line("  enum " + java + " {");
    List<String> values = enumeration.values();
    for (int i = 0; i < values.size(); i++) {
      line("    " + JavaNames.enumConstant(values.get(i)) + "(" + str(values.get(i)) + ")" + (i + 1 < values.size() ? "," : ";"));
    }
    line("");
    line("    private final java.lang.String $wire;");
    line("");
    line("    " + java + "(java.lang.String $wire) {");
    line("      this.$wire = $wire;");
    line("    }");
    line("");
    line("    /** The value on the wire. */");
    line("    public java.lang.String wire() {");
    line("      return $wire;");
    line("    }");
    line("");
    line("    /** The constant whose value on the wire is {@code value}, if there is one. */");
    declare("the named type " + name, "fromWire", JType.generic("java.util.Optional", "java/util/Optional", nested(java)), List.of(STRING));
    // An enum's class signature names it as its supertype's argument: java.lang.Enum<Interface$Name>.
    int signature = JavaText.modifiedLength(JType.generic("java.lang.Enum", "java/lang/Enum", nested(java)).signature());
    if (signature > JavaText.CONSTANT_BYTES) {
      throw new Refusal("the named type " + name + ": its class signature would be " + signature + " bytes; one class-file constant holds at most "
          + JavaText.CONSTANT_BYTES);
    }
    line("    public static java.util.Optional<" + java + "> fromWire(java.lang.String $value) {");
    line("      for (" + java + " $constant : values()) {");
    line("        if ($constant.$wire.equals($value)) {");
    line("          return java.util.Optional.of($constant);");
    line("        }");
    line("      }");
    line("      return java.util.Optional.empty();");
    line("    }");
    line("  }");
  }

  private void error(String name, DeclaredError error) {
    String java = names.type(name);
    line("  /** The declared error {@code " + name + "}" + (error.details().isPresent() ? ", with details" : "") + ". */");
    line("  final class " + java + " extends caravan.rpc.RpcDeclaredError {");
    line("    private static final long serialVersionUID = 1L;");
    line("");
    line("    /** The error's code on the wire. */");
    line("    public static final java.lang.String CODE = " + str(name) + ";");
    line("");
    Optional<Type> details = error.details();
    if (details.isPresent()) {
      JType detailsType = java(details.get(), true);
      String type = detailsType.source();
      declare("the declared error " + name, "<init>", VOID, List.of(STRING, detailsType));
      declare("the declared error " + name, "details", detailsType, List.of());
      line("    private final transient " + type + " $details;");
      line("");
      line("    public " + java + "(java.lang.String message, " + type + " details) {");
      line("      super(CODE, message, java.util.Objects.requireNonNull(details, " + str("details") + "));");
      line("      this.$details = details;");
      line("    }");
      line("");
      line("    /** The error's details. */");
      line("    @java.lang.Override");
      line("    public " + type + " details() {");
      line("      return $details;");
      line("    }");
    } else {
      line("    public " + java + "(java.lang.String message) {");
      line("      super(CODE, message, null);");
      line("    }");
      line("");
      line("    /** The error with an empty message. */");
      line("    public " + java + "() {");
      line("      this(" + str("") + ");");
      line("    }");
    }
    line("  }");
  }

  // ----- default values -----

  /**
   * A double as a Java literal: the SDK's own shortest spelling ({@link NumberText#spell}, the same
   * digits on every JDK, unlike {@link Double#toString} on JDK 17) with the suffix {@code d}, which
   * javac reads back as the same double; {@code -0.0d} for negative zero, which that spelling writes
   * as {@code 0}.
   */
  static String number(double value) {
    if (value == 0 && 1 / value < 0) {
      return "-0.0d";
    }
    return NumberText.spell(value) + "d";
  }

  /**
   * {@code value} as an argument of {@code Plumbing.list(T...)}, where {@code type} is {@code T}:
   * an expression whose type is {@code T} itself, never the null type. A varargs call with one
   * argument is ambiguous only when that argument could be the array {@code T[]}; {@code T} is a
   * boxed scalar, {@code String}, {@code byte[]}, a list, a map or a nested type, none of which is
   * an array of {@code T}, and the null literal is the one expression that could be either. So
   * {@code null} is written cast, {@code (T) null}, and one element, no element and a null element
   * stay three different lists. Every element of a list and every value of a map is written here.
   */
  private String element(JsonValue value, Type type) {
    return value == JsonValue.NullValue.NULL ? "(" + type(type, true) + ") null" : value(value, type);
  }

  /** {@code value}, a default the reader has checked against {@code type}, as a Java expression. */
  private String value(JsonValue value, Type type) {
    if (value == JsonValue.NullValue.NULL) {
      return "null";
    }
    if (type instanceof Type.Scalar) {
      switch (((Type.Scalar) type).kind()) {
        case BOOLEAN:
          return Boolean.toString(((JsonValue.BooleanValue) value).value());
        case INTEGER:
          return (long) ((JsonValue.NumberValue) value).value() + "L";
        case NUMBER:
          return number(((JsonValue.NumberValue) value).value());
        case STRING:
          return str(((JsonValue.StringValue) value).value());
        case BYTES:
          return "caravan.rpc.generated.Plumbing.bytes(" + str(((JsonValue.StringValue) value).value()) + ")";
        default:
          throw new IllegalStateException();
      }
    }
    if (type instanceof Type.ListOf) {
      Type items = ((Type.ListOf) type).items();
      StringBuilder list = new StringBuilder("caravan.rpc.generated.Plumbing.<" + type(items, true) + ">list(");
      List<JsonValue> elements = ((JsonValue.ArrayValue) value).items();
      for (int i = 0; i < elements.size(); i++) {
        list.append(i == 0 ? "" : ", ").append(element(elements.get(i), items));
      }
      return list.append(')').toString();
    }
    if (type instanceof Type.MapOf) {
      Map<String, JsonValue> members = ((JsonValue.ObjectValue) value).members();
      Type values = ((Type.MapOf) type).values();
      StringBuilder keys = new StringBuilder("caravan.rpc.generated.Plumbing.<java.lang.String>list(");
      StringBuilder items = new StringBuilder("caravan.rpc.generated.Plumbing.<" + type(values, true) + ">list(");
      boolean first = true;
      for (Map.Entry<String, JsonValue> member : members.entrySet()) {
        keys.append(first ? "" : ", ").append(str(member.getKey()));
        items.append(first ? "" : ", ").append(element(member.getValue(), values));
        first = false;
      }
      return "caravan.rpc.generated.Plumbing.<" + type(values, true) + ">map(" + keys + "), " + items + "))";
    }
    String name = ((Type.Ref) type).name();
    NamedType named = d.types().get(name);
    if (named instanceof NamedType.Enumeration) {
      return names.type(name) + "." + JavaNames.enumConstant(((JsonValue.StringValue) value).value());
    }
    Map<String, JsonValue> members = ((JsonValue.ObjectValue) value).members();
    StringBuilder struct = new StringBuilder("new " + names.type(name) + "(");
    boolean first = true;
    for (NamedType.Field field : ((NamedType.Struct) named).fields()) {
      JsonValue member = members.get(field.name());
      struct.append(first ? "" : ", ").append(member == null ? "null" : value(member, field.schema()));
      first = false;
    }
    return struct.append(')').toString();
  }

  // ----- plumbing -----

  private void handle() {
    String marker = "new java.lang.String[] {" + str("java") + ", " + str(options.path()) + ", " + str(self) + ", " + str(d.version()) + ", " + str(digest)
        + "}";
    JType interfaceType = JType.of(self, internal(self));
    JType blockingType = nested(names.blocking());
    JType invoker = JType.of("caravan.rpc.generated.Invoker", "caravan/rpc/generated/Invoker");
    declare("the interface " + self, "$caller", interfaceType, List.of(invoker));
    declare("the interface " + self, "$blocking", blockingType, List.of(interfaceType));
    JType handle = options.caller()
        ? new JType("", "Lcaravan/rpc/Caller;", "Lcaravan/rpc/Caller<" + interfaceType.signature() + blockingType.signature() + ">;")
        : new JType("", "Lcaravan/rpc/Wagon;",
            "Lcaravan/rpc/Wagon<" + interfaceType.signature() + nested(names.provider()).signature() + blockingType.signature() + ">;");
    declare("the interface " + self, "$wagon", handle, List.of());
    if (options.caller()) {
      line("  private static caravan.rpc.Caller<" + self + ", " + names.blocking() + "> $wagon() {");
      line("    return caravan.rpc.generated.Plumbing.caller(");
      line("        " + marker + ",");
    } else {
      line("  private static caravan.rpc.Wagon<" + self + ", " + names.provider() + ", " + names.blocking() + "> $wagon() {");
      line("    return caravan.rpc.generated.Plumbing.wagon(");
      line("        " + marker + ",");
      line("        " + names.provider() + ".class,");
    }
    line("        () -> $description(),");
    line("        $invoker -> $caller($invoker),");
    line("        $calls -> $blocking($calls),");
    line("        java.lang.invoke.MethodHandles.lookup(),");
    // The classes the codec binds to the description, by position: each method's arguments, then
    // each named type, then each declared error, in the description's order.
    List<String> classes = new ArrayList<>();
    for (Method method : d.methods()) {
      classes.add(names.args(method.name()));
    }
    for (String name : d.types().keySet()) {
      classes.add(names.type(name));
    }
    for (String name : d.errors().keySet()) {
      classes.add(names.type(name));
    }
    if (classes.isEmpty()) {
      line("        new java.lang.Class<?>[] {});");
    } else {
      line("        new java.lang.Class<?>[] {");
      for (int i = 0; i < classes.size(); i++) {
        line("          " + classes.get(i) + ".class" + (i + 1 < classes.size() ? "," : ""));
      }
      line("        });");
    }
    line("  }");
  }

  private void description() {
    line("  /** The description this file was generated from, byte for byte. */");
    line("  private static java.lang.String $description() {");
    List<String> pieces = JavaText.pieceLiterals(text);
    line("    return caravan.rpc.generated.Plumbing.text(");
    for (int i = 0; i < pieces.size(); i++) {
      line("        " + pieces.get(i) + (i + 1 < pieces.size() ? "," : ");"));
    }
    line("  }");
  }

  private void callerView() {
    line("  private static " + self + " $caller(caravan.rpc.generated.Invoker $invoker) {");
    line("    return new " + self + "() {");
    boolean first = true;
    for (Method method : d.methods()) {
      if (!first) {
        line("");
      }
      first = false;
      line("      @java.lang.Override");
      line("      public " + future(resultBoxed(method)).source() + " " + JavaNames.method(method.name())
          + "(caravan.rpc.CallContext $ctx, " + names.args(method.name()) + " $args) {");
      String local = options.caller()
          ? "null"
          : "(" + names.provider() + " $provider, caravan.rpc.CallContext $c, " + names.args(method.name()) + " $a) -> $local$"
              + JavaNames.member(method.name()) + "($provider, $c, $a)";
      line("        return $invoker.call(" + str(method.name()) + ", $ctx, $args, " + local + ");");
      line("      }");
    }
    line("    };");
    line("  }");
  }

  private void blockingView() {
    line("  private static " + names.blocking() + " $blocking(" + self + " $calls) {");
    line("    return new " + names.blocking() + "() {");
    boolean first = true;
    for (Method method : d.methods()) {
      if (!first) {
        line("");
      }
      first = false;
      String result = resultPlain(method).source();
      line("      @java.lang.Override");
      line("      public " + result + " " + JavaNames.method(method.name()) + "(caravan.rpc.CallContext $ctx, " + names.args(method.name()) + " $args) {");
      String call = "caravan.rpc.generated.Plumbing.await($calls." + JavaNames.method(method.name()) + "($ctx, $args));";
      line("        " + (method.result().isPresent() ? "return " : "") + call);
      line("      }");
    }
    line("    };");
    line("  }");
  }

  private void local(Method method) {
    String input = names.input(method.name());
    declare("method " + method.name(), "$local$" + JavaNames.member(method.name()), stage(resultBoxed(method)),
        List.of(nested(names.provider()), CONTEXT, nested(names.args(method.name()))));
    line("  private static " + stage(resultBoxed(method)).source() + " $local$" + JavaNames.member(method.name()) + "("
        + names.provider() + " $provider, caravan.rpc.CallContext $ctx, " + names.args(method.name()) + " $args) {");
    if (method.params().isEmpty()) {
      line("    return $provider." + JavaNames.method(method.name()) + "($ctx, new " + input + "());");
    } else {
      line("    return $provider." + JavaNames.method(method.name()) + "($ctx, new " + input + "(");
      List<Param> params = method.params();
      for (int i = 0; i < params.size(); i++) {
        Param param = params.get(i);
        String member = JavaNames.member(param.name());
        String argument = param.hasDefault()
            ? "$args." + member + "().orDefault(" + input + "::$default$" + member + ")"
            : "$args." + member + "()";
        line("        " + argument + (i + 1 < params.size() ? "," : "));"));
      }
    }
    line("  }");
  }
}

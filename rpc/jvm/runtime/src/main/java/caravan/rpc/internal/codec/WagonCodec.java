package caravan.rpc.internal.codec;

import caravan.rpc.Opt;
import caravan.rpc.RpcDeclaredError;
import caravan.rpc.description.DeclaredError;
import caravan.rpc.description.Description;
import caravan.rpc.description.Method;
import caravan.rpc.description.NamedType;
import caravan.rpc.description.Param;
import caravan.rpc.description.ReadDescription;
import caravan.rpc.description.Type;
import caravan.rpc.internal.codec.CodecFault.Path;
import caravan.rpc.internal.json.JsonNode;
import java.lang.invoke.MethodHandle;
import java.lang.invoke.MethodHandles;
import java.lang.invoke.MethodType;
import java.lang.reflect.ParameterizedType;
import java.lang.reflect.RecordComponent;
import java.util.ArrayList;
import java.util.Collections;
import java.util.IdentityHashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;

/**
 * The codec of one generated file, built from its description and bound to its classes when the
 * file's handle is made. It is declarative: the description says what each value is, and the
 * classes the file lists say which Java type holds it, by position (each method's arguments, then
 * each named type, then each declared error, in the description's order). The generator's naming
 * rules stay in the generator; the runtime matches by position and checks every match (record
 * components, their types, enum values, error constructors) against the description, so a file
 * that does not match fails when its class is first used, saying to generate it again.
 *
 * <p>Values are reached through the file's own {@link MethodHandles.Lookup}, so a generated file in
 * a named module needs neither to export nor to open its package. The one exception is a record
 * of more than 200 parameter slots, which a method handle cannot spread: it is made by
 * reflection, so its package must be exported or opened to the module {@code caravan.rpc}
 * ({@code exports p to caravan.rpc;} or {@code opens p to caravan.rpc;}, either one); otherwise the
 * file fails when its class is first used, saying so. On the class path nothing is needed.
 */
public final class WagonCodec {
  private final Description description;
  private final Map<String, MethodCodec> methods;
  private final Map<String, ErrorCodec> errors;

  /** A declared error: its class, its details codec (null when declared without), and its constructor. */
  record ErrorCodec(Class<?> type, ValueCodec details, MethodHandle constructor) {}

  /**
   * Binds {@code read} to {@code classes} through {@code lookup}, whose class is the generated
   * interface.
   *
   * @throws IllegalStateException when the classes do not match the description
   */
  public WagonCodec(ReadDescription read, MethodHandles.Lookup lookup, Class<?>[] classes) {
    this.description = read.description();
    Description d = description;
    int expected = d.methods().size() + d.types().size() + d.errors().size();
    if (classes.length != expected) {
      throw mismatch("it lists " + classes.length + " classes for " + expected + " methods, named types and declared errors");
    }
    Binder binder = new Binder(lookup);
    int at = d.methods().size();
    for (String name : d.types().keySet()) {
      binder.classes.put(name, classes[at++]);
    }
    for (Map.Entry<String, NamedType> entry : d.types().entrySet()) {
      binder.named(entry.getKey(), entry.getValue());
    }
    for (String name : d.types().keySet()) {
      binder.reference(name);
    }
    Map<String, ErrorCodec> errorCodecs = new LinkedHashMap<>();
    for (Map.Entry<String, DeclaredError> entry : d.errors().entrySet()) {
      errorCodecs.put(entry.getKey(), binder.error(entry.getKey(), entry.getValue(), classes[at++]));
    }
    this.errors = Collections.unmodifiableMap(errorCodecs);
    Map<String, MethodCodec> methodCodecs = new LinkedHashMap<>();
    for (int i = 0; i < d.methods().size(); i++) {
      Method method = d.methods().get(i);
      methodCodecs.put(method.name(), binder.method(read, method, classes[i]));
    }
    this.methods = Collections.unmodifiableMap(methodCodecs);
  }

  /** The description bound. */
  public Description description() {
    return description;
  }

  /** The codec of the method {@code name} (its wire name), or null when the interface has none. */
  public MethodCodec method(String name) {
    return methods.get(name);
  }

  /** Every method's codec, by wire name, in the description's order. */
  public Map<String, MethodCodec> methods() {
    return methods;
  }

  /**
   * A declared error's details as JSON text: null when the error is declared without details, or
   * when {@code error}'s class is not the generated class of its code.
   *
   * @throws CodecFault when the details do not fit their type
   */
  public String encodeDetails(RpcDeclaredError error) {
    ErrorCodec codec = errors.get(error.code());
    if (codec == null || codec.details() == null) {
      return null;
    }
    StringBuilder out = new StringBuilder();
    codec.details().encode(error.details(), out, Path.child(null, "details"), 3);
    return out.toString();
  }

  /** Whether {@code error} is the generated class of its code: the declared error itself, not another class with its code. */
  public boolean declares(RpcDeclaredError error) {
    ErrorCodec codec = errors.get(error.code());
    return codec != null && codec.type() == error.getClass();
  }

  /**
   * The declared error {@code code} as a caller receives it ({@code wire/interface.md} §6), when
   * {@code details} (null for absent) fit its declaration: an error declared without details
   * arrives with none, one declared with details arrives with details that decode. Empty when
   * they do not, or when {@code code} is not declared: the caller then receives the generic error.
   */
  public Optional<RpcDeclaredError> declaredError(String code, String message, JsonNode details) {
    ErrorCodec codec = errors.get(code);
    if (codec == null) {
      return Optional.empty();
    }
    boolean absent = details == null || details instanceof JsonNode.LiteralNode && ((JsonNode.LiteralNode) details).literal() == JsonNode.Literal.NULL;
    Object decoded = null;
    if (codec.details() == null) {
      if (!absent) {
        return Optional.empty();
      }
    } else {
      if (absent) {
        return Optional.empty();
      }
      try {
        decoded = codec.details().decode(details, Path.child(null, "details"));
      } catch (CodecFault fault) {
        return Optional.empty();
      }
    }
    try {
      Object made = codec.details() == null ? codec.constructor().invoke(message) : codec.constructor().invoke(message, decoded);
      return Optional.of((RpcDeclaredError) made);
    } catch (RuntimeException | Error e) {
      throw e;
    } catch (Throwable e) {
      throw new IllegalStateException(e);
    }
  }

  static IllegalStateException mismatch(String why) {
    return new IllegalStateException("caravan-rpc: a generated file does not match its description (" + why + "); generate the file again");
  }

  /** Builds codecs, checking each class against what the description says it holds. */
  private static final class Binder {
    final MethodHandles.Lookup lookup;
    final Map<String, Class<?>> classes = new LinkedHashMap<>();
    final Map<String, ValueCodec.Deferred> named = new LinkedHashMap<>();
    final Map<String, NamedType> types = new LinkedHashMap<>();

    Binder(MethodHandles.Lookup lookup) {
      this.lookup = lookup;
    }

    void named(String name, NamedType type) {
      types.put(name, type);
      named.put(name, new ValueCodec.Deferred());
    }

    ValueCodec reference(String name) {
      ValueCodec.Deferred codec = named.get(name);
      if (codec.target == null) {
        // Filled before its fields compile: a type that holds itself finds the deferred codec.
        codec.target = new Placeholder();
        codec.target = build(name, types.get(name), classes.get(name));
      }
      return codec;
    }

    /** Stands for a named type while its own fields compile. */
    private static final class Placeholder implements ValueCodec {
      @Override
      public void encode(Object value, StringBuilder out, Path at, int depth) {
        throw new IllegalStateException("a named type is used before it is built");
      }

      @Override
      public Object decode(JsonNode node, Path at) {
        throw new IllegalStateException("a named type is used before it is built");
      }
    }

    ValueCodec compile(Type type) {
      ValueCodec inner;
      if (type instanceof Type.Scalar) {
        switch (((Type.Scalar) type).kind()) {
          case BOOLEAN:
            inner = ValueCodec.BOOLEAN;
            break;
          case INTEGER:
            inner = ValueCodec.INTEGER;
            break;
          case NUMBER:
            inner = ValueCodec.NUMBER;
            break;
          case STRING:
            inner = ValueCodec.STRING;
            break;
          default:
            inner = ValueCodec.BYTES;
        }
      } else if (type instanceof Type.ListOf) {
        inner = ValueCodec.list(compile(((Type.ListOf) type).items()));
      } else if (type instanceof Type.MapOf) {
        inner = ValueCodec.map(compile(((Type.MapOf) type).values()));
      } else {
        inner = reference(((Type.Ref) type).name());
      }
      return ValueCodec.nullable(inner, type.nullable());
    }

    private ValueCodec build(String name, NamedType type, Class<?> cls) {
      if (type instanceof NamedType.Enumeration) {
        List<String> values = ((NamedType.Enumeration) type).values();
        Object[] constants = cls.getEnumConstants();
        if (!cls.isEnum() || constants == null || constants.length != values.size()) {
          throw mismatch("the named type " + name + " is not an enum of " + values.size() + " constants");
        }
        Map<Object, String> wireOf = new IdentityHashMap<>();
        MethodHandle wire;
        try {
          wire = lookup.findVirtual(cls, "wire", MethodType.methodType(String.class)).asType(MethodType.methodType(Object.class, Object.class));
        } catch (ReflectiveOperationException e) {
          throw mismatch("the enum " + name + " has no wire()");
        }
        for (int i = 0; i < constants.length; i++) {
          Object value = Invoke.get(wire, constants[i]);
          if (!values.get(i).equals(value)) {
            throw mismatch("the enum " + name + "'s constant " + constants[i] + " has the wire value " + value + ", not " + values.get(i));
          }
          wireOf.put(constants[i], values.get(i));
        }
        return ValueCodec.enumeration(cls, wireOf);
      }
      List<NamedType.Field> fields = ((NamedType.Struct) type).fields();
      RecordComponent[] components = record(cls, fields.size(), "the named type " + name);
      List<ValueCodec.Field> out = new ArrayList<>();
      for (int i = 0; i < fields.size(); i++) {
        NamedType.Field field = fields.get(i);
        check(components[i], field.schema(), false, "the field " + field.name() + " of " + name);
        out.add(new ValueCodec.Field(field.name(), field.required(), compile(field.schema()), accessor(components[i])));
      }
      return ValueCodec.struct(cls, out, constructor(cls, components));
    }

    ErrorCodec error(String name, DeclaredError error, Class<?> cls) {
      if (!RpcDeclaredError.class.isAssignableFrom(cls)) {
        throw mismatch("the declared error " + name + " is not a caravan.rpc.RpcDeclaredError");
      }
      try {
        if (error.details().isPresent()) {
          Type details = error.details().get();
          MethodHandle constructor = lookup.findConstructor(cls, MethodType.methodType(void.class, String.class, erasure(details, true)));
          return new ErrorCodec(cls, compile(details), constructor.asType(MethodType.methodType(Object.class, String.class, Object.class)));
        }
        MethodHandle constructor = lookup.findConstructor(cls, MethodType.methodType(void.class, String.class));
        return new ErrorCodec(cls, null, constructor.asType(MethodType.methodType(Object.class, String.class)));
      } catch (ReflectiveOperationException e) {
        throw mismatch("the declared error " + name + " has no constructor for its message" + (error.details().isPresent() ? " and details" : ""));
      }
    }

    MethodCodec method(ReadDescription read, Method method, Class<?> args) {
      List<Param> params = method.params();
      String owner = "the arguments of " + method.name();
      RecordComponent[] components = record(args, params.size(), owner);
      List<MethodCodec.ParamCodec> out = new ArrayList<>();
      for (int i = 0; i < params.size(); i++) {
        Param param = params.get(i);
        if (param.hasDefault()) {
          java.lang.reflect.Type generic = components[i].getGenericType();
          if (!(generic instanceof ParameterizedType) || ((ParameterizedType) generic).getRawType() != Opt.class
              || !matches(((ParameterizedType) generic).getActualTypeArguments()[0], param.schema(), true)) {
            throw mismatch("the parameter " + param.name() + " of " + method.name() + " is not an Opt of its type");
          }
        } else {
          check(components[i], param.schema(), false, "the parameter " + param.name() + " of " + method.name());
        }
        out.add(new MethodCodec.ParamCodec(param.name(), param.hasDefault(), param.schema().nullable(), compile(param.schema()), accessor(components[i])));
      }
      ValueCodec result = method.result().map(this::compile).orElse(null);
      MethodHandle view = view(lookup.lookupClass(), args, method.name());
      return new MethodCodec(read.description().name(), method, out, constructor(args, components), result, view);
    }

    // The caller view's method of one Args class: each method of a generated interface takes the
    // context and its own Args record, so the record finds it with no name.
    private MethodHandle view(Class<?> callerView, Class<?> args, String method) {
      for (java.lang.reflect.Method m : callerView.getMethods()) {
        Class<?>[] p = m.getParameterTypes();
        if (java.lang.reflect.Modifier.isAbstract(m.getModifiers()) && p.length == 2 && p[0] == caravan.rpc.CallContext.class && p[1] == args) {
          try {
            return lookup.unreflect(m).asType(MethodType.methodType(Object.class, Object.class, caravan.rpc.CallContext.class, Object.class));
          } catch (IllegalAccessException e) {
            throw new IllegalStateException(e);
          }
        }
      }
      throw mismatch("the caller view has no method for " + method);
    }

    private RecordComponent[] record(Class<?> cls, int count, String owner) {
      RecordComponent[] components = cls.isRecord() ? cls.getRecordComponents() : null;
      if (components == null || components.length != count) {
        throw mismatch(owner + " is not a record of " + count + " components");
      }
      return components;
    }

    private void check(RecordComponent component, Type type, boolean boxed, String owner) {
      if (!matches(component.getGenericType(), type, boxed)) {
        throw mismatch(owner + " is a " + component.getGenericType().getTypeName() + ", not what the description says");
      }
    }

    private MethodHandle accessor(RecordComponent component) {
      try {
        return lookup.unreflect(component.getAccessor()).asType(MethodType.methodType(Object.class, Object.class));
      } catch (IllegalAccessException e) {
        throw new IllegalStateException(e);
      }
    }

    // A method handle spreads at most about 250 parameter slots (each long or double takes two),
    // and a generated record may take 254; one above this many is made by reflection instead.
    private static final int SPREAD_SLOTS = 200;

    private Invoke.Maker constructor(Class<?> cls, RecordComponent[] components) {
      Class<?>[] types = new Class<?>[components.length];
      int slots = 0;
      for (int i = 0; i < types.length; i++) {
        types[i] = components[i].getType();
        slots += types[i] == long.class || types[i] == double.class ? 2 : 1;
      }
      if (slots <= SPREAD_SLOTS) {
        MethodHandle canonical;
        try {
          canonical = lookup.findConstructor(cls, MethodType.methodType(void.class, types));
        } catch (ReflectiveOperationException e) {
          throw mismatch(cls.getName() + " has no canonical constructor");
        }
        return Invoke.of(canonical.asType(MethodType.genericMethodType(types.length)).asSpreader(Object[].class, types.length));
      }
      // Reflection needs the record's package to be readable by this module: always on the class
      // path, and in a named module when the package is exported or opened to caravan.rpc.
      Module module = cls.getModule();
      String pkg = cls.getPackageName();
      if (module.isNamed() && !module.isExported(pkg, WagonCodec.class.getModule()) && !module.isOpen(pkg, WagonCodec.class.getModule())) {
        throw new IllegalStateException("caravan-rpc: " + cls.getName() + " takes " + slots + " parameter slots, more than a method handle spreads, so"
            + " the SDK makes it by reflection; export or open the package " + pkg + " to the module " + WagonCodec.class.getModule().getName());
      }
      try {
        return Invoke.of(cls.getDeclaredConstructor(types));
      } catch (NoSuchMethodException e) {
        throw mismatch(cls.getName() + " has no canonical constructor");
      }
    }

    /** Whether {@code actual} is the Java type the generator writes for {@code type}: primitive for a non-null scalar unless {@code boxed}. */
    private boolean matches(java.lang.reflect.Type actual, Type type, boolean boxed) {
      if (type instanceof Type.ListOf) {
        return actual instanceof ParameterizedType && ((ParameterizedType) actual).getRawType() == List.class
            && matches(((ParameterizedType) actual).getActualTypeArguments()[0], ((Type.ListOf) type).items(), true);
      }
      if (type instanceof Type.MapOf) {
        return actual instanceof ParameterizedType && ((ParameterizedType) actual).getRawType() == Map.class
            && ((ParameterizedType) actual).getActualTypeArguments()[0] == String.class
            && matches(((ParameterizedType) actual).getActualTypeArguments()[1], ((Type.MapOf) type).values(), true);
      }
      return actual == erasure(type, boxed);
    }

    /** The class the generator writes for {@code type}. */
    private Class<?> erasure(Type type, boolean boxed) {
      if (type instanceof Type.ListOf) {
        return List.class;
      }
      if (type instanceof Type.MapOf) {
        return Map.class;
      }
      if (type instanceof Type.Ref) {
        return classes.get(((Type.Ref) type).name());
      }
      boolean box = boxed || type.nullable();
      switch (((Type.Scalar) type).kind()) {
        case BOOLEAN:
          return box ? Boolean.class : boolean.class;
        case INTEGER:
          return box ? Long.class : long.class;
        case NUMBER:
          return box ? Double.class : double.class;
        case STRING:
          return String.class;
        default:
          return byte[].class;
      }
    }
  }
}

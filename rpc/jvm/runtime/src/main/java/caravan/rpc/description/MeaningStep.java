package caravan.rpc.description;

import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.json.JsonValue;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * Step 4 of reading: the meaning ({@code wire/interface.md} §3, §4, §7, §12, §13). Only the rule
 * name is binding here; the position points at the value that states the fault.
 */
final class MeaningStep {
  private MeaningStep() {}

  private static final double MAX_SAFE_INTEGER = 9007199254740991.0;
  private static final String BASE64_DIGITS = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

  /** Step 4: throws the diagnostic of a meaning fault, if any. */
  static void check(StructureStep.Located located) {
    new Checker(located).run();
  }

  /**
   * Padded standard base64 in its one spelling ({@code wire/wire-v2.md} §3): the alphabet's
   * characters in groups of four, the last group ending in {@code =} or {@code ==} at most, and
   * the unused low bits of the last digit zero ({@code QQ==} is, {@code QR==} is not).
   */
  static boolean isPaddedBase64(String text) {
    int length = text.length();
    if (length % 4 != 0) {
      return false;
    }
    int pad = text.endsWith("==") ? 2 : text.endsWith("=") ? 1 : 0;
    for (int i = 0; i < length - pad; i += 1) {
      if (BASE64_DIGITS.indexOf(text.charAt(i)) < 0) {
        return false;
      }
    }
    if (pad == 2) {
      return (BASE64_DIGITS.indexOf(text.charAt(length - 3)) & 0x0f) == 0;
    }
    if (pad == 1) {
      return (BASE64_DIGITS.indexOf(text.charAt(length - 2)) & 0x03) == 0;
    }
    return true;
  }

  /** The reference a type holds directly, through lists and maps but not through named types, or null. */
  private static Type.Ref reference(Type schema) {
    Type t = schema;
    while (t instanceof Type.ListOf || t instanceof Type.MapOf) {
      t = t instanceof Type.ListOf ? ((Type.ListOf) t).items() : ((Type.MapOf) t).values();
    }
    return t instanceof Type.Ref ? (Type.Ref) t : null;
  }

  private static List<Type> typesOf(Description d) {
    List<Type> out = new ArrayList<>();
    for (Method method : d.methods()) {
      for (Param param : method.params()) {
        out.add(param.schema());
      }
      method.result().ifPresent(out::add);
    }
    for (DeclaredError declared : d.errors().values()) {
      declared.details().ifPresent(out::add);
    }
    for (NamedType named : d.types().values()) {
      if (named instanceof NamedType.Struct) {
        for (NamedType.Field field : ((NamedType.Struct) named).fields()) {
          out.add(field.schema());
        }
      }
    }
    return out;
  }

  private static final class Checker {
    private final StructureStep.Located located;
    private final Description d;

    Checker(StructureStep.Located located) {
      this.located = located;
      this.d = located.description();
    }

    private DescriptionException fail(Object value, Rule rule, String expected, String message) {
      return Faults.at(located.bytes(), located.offsetOf(value), rule, expected, message);
    }

    void run() {
      duplicateNames();
      dangling();
      structFields();
      camelCollisions();
      requiredCycles();
      unused();
      defaults();
    }

    private void duplicateNames() {
      Set<String> seen = new HashSet<>();
      for (Method method : d.methods()) {
        if (!seen.add(method.name())) {
          throw fail(method, Rule.DUPLICATE_NAME, "a unique method name", "two methods are called " + method.name() + "; rename one");
        }
      }
      for (Method method : d.methods()) {
        Set<String> names = new HashSet<>();
        for (Param param : method.params()) {
          if (!names.add(param.name())) {
            throw fail(
                param,
                Rule.DUPLICATE_NAME,
                "a unique parameter name",
                "method " + method.name() + " has two parameters called " + param.name() + "; rename one");
          }
        }
      }
      for (Map.Entry<String, DeclaredError> entry : d.errors().entrySet()) {
        if (d.types().containsKey(entry.getKey())) {
          throw fail(
              entry.getValue(),
              Rule.DUPLICATE_NAME,
              "a name that is not a named type",
              entry.getKey() + " is both a declared error and a named type; rename one");
        }
      }
    }

    private interface Named {
      String name();

      Object located();
    }

    private void collisions(List<Named> values, String what) {
      Map<String, String> forms = new HashMap<>();
      for (Named value : values) {
        String form = Names.camelCase(value.name());
        String other = forms.get(form);
        if (other != null) {
          throw fail(
              value.located(),
              Rule.CAMEL_COLLISION,
              "a name whose camelCase form is not " + form,
              what + " " + other + " and " + value.name() + " have one camelCase form, " + form + "; rename one");
        }
        forms.put(form, value.name());
      }
    }

    private static Named named(String name, Object located) {
      return new Named() {
        @Override
        public String name() {
          return name;
        }

        @Override
        public Object located() {
          return located;
        }
      };
    }

    private void camelCollisions() {
      List<Named> methods = new ArrayList<>();
      for (Method method : d.methods()) {
        methods.add(named(method.name(), method));
      }
      collisions(methods, "methods");
      for (Method method : d.methods()) {
        List<Named> params = new ArrayList<>();
        for (Param param : method.params()) {
          params.add(named(param.name(), param));
        }
        collisions(params, "parameters of method " + method.name() + ":");
      }
      for (Map.Entry<String, NamedType> entry : d.types().entrySet()) {
        if (entry.getValue() instanceof NamedType.Struct) {
          List<Named> fields = new ArrayList<>();
          for (NamedType.Field field : ((NamedType.Struct) entry.getValue()).fields()) {
            fields.add(named(field.name(), field));
          }
          collisions(fields, "fields of struct " + entry.getKey() + ":");
        }
      }
    }

    private void dangling() {
      for (Type schema : typesOf(d)) {
        Type.Ref ref = reference(schema);
        if (ref != null && !d.types().containsKey(ref.name())) {
          throw fail(
              ref,
              Rule.DANGLING_REFERENCE,
              "the name of a $defs entry",
              "\"#/$defs/" + ref.name() + "\" names no entry of \"$defs\"; declare " + ref.name() + " or correct the reference");
        }
      }
      for (Method method : d.methods()) {
        for (String error : method.errors()) {
          if (!d.errors().containsKey(error)) {
            throw fail(
                method,
                Rule.DANGLING_ERROR,
                "the name of a declared error",
                "method " + method.name() + " lists " + error + ", which \"errors\" does not declare; declare it or remove it");
          }
        }
      }
    }

    private void structFields() {
      for (StructureStep.UnknownRequired unknown : located.unknownRequired()) {
        throw Faults.at(
            located.bytes(),
            unknown.offset(),
            Rule.UNKNOWN_REQUIRED,
            "a field of the struct",
            "\"required\" of struct "
                + unknown.struct()
                + " lists "
                + JsonStrings.quote(unknown.entry())
                + ", which it has no field for; remove it or add the field");
      }
      for (Map.Entry<String, NamedType> entry : d.types().entrySet()) {
        if (!(entry.getValue() instanceof NamedType.Struct)) {
          continue;
        }
        for (NamedType.Field field : ((NamedType.Struct) entry.getValue()).fields()) {
          if (!field.required() && !field.schema().nullable()) {
            throw fail(
                field,
                Rule.OMITTABLE_NOT_NULLABLE,
                "a nullable type",
                "field "
                    + field.name()
                    + " of struct "
                    + entry.getKey()
                    + " may be left out, so its type must be nullable; make it nullable or list it in \"required\"");
          }
        }
      }
    }

    /** A cycle of required, non-null struct references has no finite value. */
    private void requiredCycles() {
      Map<String, NamedType> types = d.types();
      Map<String, List<String>> edges = new LinkedHashMap<>();
      for (Map.Entry<String, NamedType> entry : types.entrySet()) {
        if (!(entry.getValue() instanceof NamedType.Struct)) {
          continue;
        }
        List<String> targets = new ArrayList<>();
        for (NamedType.Field field : ((NamedType.Struct) entry.getValue()).fields()) {
          Type t = field.schema();
          if (field.required() && t instanceof Type.Ref && !t.nullable() && types.get(((Type.Ref) t).name()) instanceof NamedType.Struct) {
            targets.add(((Type.Ref) t).name());
          }
        }
        edges.put(entry.getKey(), targets);
      }
      // Depth first, without recursion: a description may hold a long chain of structs.
      Map<String, Boolean> open = new HashMap<>(); // true while on the path, false when done
      for (String root : edges.keySet()) {
        if (open.containsKey(root)) {
          continue;
        }
        List<String> path = new ArrayList<>();
        Deque<int[]> cursor = new ArrayDeque<>();
        open.put(root, true);
        path.add(root);
        cursor.push(new int[] {0});
        while (!path.isEmpty()) {
          String name = path.get(path.size() - 1);
          List<String> targets = edges.getOrDefault(name, List.of());
          int[] next = cursor.peek();
          if (next[0] < targets.size()) {
            String target = targets.get(next[0]);
            next[0] += 1;
            Boolean state = open.get(target);
            if (Boolean.TRUE.equals(state)) {
              List<String> cycle = new ArrayList<>(path.subList(path.indexOf(target), path.size()));
              cycle.add(target);
              throw fail(
                  types.get(target),
                  Rule.REQUIRED_CYCLE,
                  "a list, a map or a nullable reference in the cycle",
                  String.join(" -> ", cycle) + " is a cycle of required, non-null fields, so it has no finite value; make one field nullable or a list");
            }
            if (state == null) {
              open.put(target, true);
              path.add(target);
              cursor.push(new int[] {0});
            }
          } else {
            open.put(name, false);
            path.remove(path.size() - 1);
            cursor.pop();
          }
        }
      }
    }

    private void unused() {
      Set<String> reached = new HashSet<>();
      Deque<Type> pending = new ArrayDeque<>();
      for (Method method : d.methods()) {
        for (Param param : method.params()) {
          pending.push(param.schema());
        }
        method.result().ifPresent(pending::push);
      }
      for (DeclaredError declared : d.errors().values()) {
        declared.details().ifPresent(pending::push);
      }
      while (!pending.isEmpty()) {
        Type.Ref ref = reference(pending.pop());
        if (ref == null) {
          continue;
        }
        NamedType named = d.types().get(ref.name());
        if (named == null || !reached.add(ref.name())) {
          continue;
        }
        if (named instanceof NamedType.Struct) {
          for (NamedType.Field field : ((NamedType.Struct) named).fields()) {
            pending.push(field.schema());
          }
        }
      }
      for (Map.Entry<String, NamedType> entry : d.types().entrySet()) {
        if (!reached.contains(entry.getKey())) {
          throw fail(
              entry.getValue(),
              Rule.UNUSED_TYPE,
              "no " + JsonStrings.quote(entry.getKey()),
              "named type " + entry.getKey() + " is used by no method or declared error; remove it");
        }
      }
      Set<String> listed = new HashSet<>();
      for (Method method : d.methods()) {
        listed.addAll(method.errors());
      }
      for (Map.Entry<String, DeclaredError> entry : d.errors().entrySet()) {
        if (!listed.contains(entry.getKey())) {
          throw fail(
              entry.getValue(),
              Rule.UNUSED_ERROR,
              "no " + JsonStrings.quote(entry.getKey()),
              "declared error " + entry.getKey() + " is listed by no method; remove it or list it");
        }
      }
    }

    private void defaults() {
      for (Method method : d.methods()) {
        for (Param param : method.params()) {
          if (param.defaultValue().isEmpty()) {
            continue;
          }
          String problem = invalidValue(d, param.defaultValue().get(), param.schema());
          if (problem != null) {
            Integer offset = located.defaultOffsets().get(param);
            throw Faults.at(
                located.bytes(),
                offset != null ? offset : located.offsetOf(param),
                Rule.DEFAULT_INVALID,
                "a value of the parameter's type",
                "the default of parameter "
                    + param.name()
                    + " of method "
                    + method.name()
                    + " is "
                    + problem
                    + "; give a value of the parameter's type");
          }
        }
      }
    }
  }

  /** Why {@code value} is not a value of {@code schema} in {@code description}, or null when it is. */
  static String invalidValue(Description description, JsonValue value, Type schema) {
    if (value instanceof JsonValue.NullValue) {
      return schema.nullable() ? null : "null, which the type does not allow";
    }
    if (schema instanceof Type.Scalar) {
      switch (((Type.Scalar) schema).kind()) {
        case BOOLEAN:
          return value instanceof JsonValue.BooleanValue ? null : "not a boolean";
        case INTEGER:
          {
            if (!(value instanceof JsonValue.NumberValue)) {
              return "not an integer";
            }
            double number = ((JsonValue.NumberValue) value).value();
            if (Double.isInfinite(number) || number != Math.rint(number)) {
              return "not a whole number";
            }
            return Math.abs(number) > MAX_SAFE_INTEGER ? "an integer outside ±9007199254740991" : null;
          }
        case NUMBER:
          return value instanceof JsonValue.NumberValue ? null : "not a number";
        case STRING:
          return value instanceof JsonValue.StringValue ? null : "not a string";
        default:
          if (!(value instanceof JsonValue.StringValue)) {
            return "not a string";
          }
          return isPaddedBase64(((JsonValue.StringValue) value).value()) ? null : "not padded standard base64";
      }
    }
    if (schema instanceof Type.ListOf) {
      if (!(value instanceof JsonValue.ArrayValue)) {
        return "not a list";
      }
      for (JsonValue item : ((JsonValue.ArrayValue) value).items()) {
        String problem = invalidValue(description, item, ((Type.ListOf) schema).items());
        if (problem != null) {
          return "a list holding a value that is " + problem;
        }
      }
      return null;
    }
    if (schema instanceof Type.MapOf) {
      if (!(value instanceof JsonValue.ObjectValue)) {
        return "not an object";
      }
      for (Map.Entry<String, JsonValue> entry : ((JsonValue.ObjectValue) value).members().entrySet()) {
        String problem = invalidValue(description, entry.getValue(), ((Type.MapOf) schema).values());
        if (problem != null) {
          return "a map whose value " + JsonStrings.quote(entry.getKey()) + " is " + problem;
        }
      }
      return null;
    }
    String name = ((Type.Ref) schema).name();
    NamedType named = description.types().get(name);
    if (named == null) {
      return "a value of " + name + ", which names no named type";
    }
    if (named instanceof NamedType.Enumeration) {
      return value instanceof JsonValue.StringValue && ((NamedType.Enumeration) named).values().contains(((JsonValue.StringValue) value).value())
          ? null
          : "not a value of enum " + name;
    }
    if (!(value instanceof JsonValue.ObjectValue)) {
      return "not an object of struct " + name;
    }
    Map<String, JsonValue> members = ((JsonValue.ObjectValue) value).members();
    List<NamedType.Field> fields = ((NamedType.Struct) named).fields();
    for (String key : members.keySet()) {
      boolean known = false;
      for (NamedType.Field field : fields) {
        known |= field.name().equals(key);
      }
      if (!known) {
        return "a " + name + " with an unknown field " + JsonStrings.quote(key);
      }
    }
    for (NamedType.Field field : fields) {
      if (!members.containsKey(field.name())) {
        if (field.required()) {
          return "a " + name + " without its required field " + field.name();
        }
        continue;
      }
      String problem = invalidValue(description, members.get(field.name()), field.schema());
      if (problem != null) {
        return "a " + name + " whose field " + field.name() + " is " + problem;
      }
    }
    return null;
  }
}

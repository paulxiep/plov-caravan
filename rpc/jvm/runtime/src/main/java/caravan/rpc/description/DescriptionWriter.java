package caravan.rpc.description;

import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.json.JsonValue;
import caravan.rpc.internal.json.NumberText;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * The writer: a description in its one byte form ({@code wire/interface.md} §10).
 *
 * <p>Every object's members are written in UTF-16 order, sorted here and never taken from a map's
 * iteration order, with two-space indentation and one member or element per line; strings and
 * numbers are spelled as RFC 8785 spells them; the empty members are left out; the file ends with
 * one LF.
 */
final class DescriptionWriter {
  private DescriptionWriter() {}

  /** The exact bytes of {@code description}. */
  static byte[] write(Description description) {
    StringBuilder out = new StringBuilder();
    render(out, descriptionJson(description), 0);
    out.append('\n');
    return out.toString().getBytes(StandardCharsets.UTF_8);
  }

  /** A JSON value in the accepted layout at indentation {@code depth}, object keys sorted by UTF-16 code units. */
  static void render(StringBuilder out, JsonValue value, int depth) {
    if (value instanceof JsonValue.NullValue) {
      out.append("null");
    } else if (value instanceof JsonValue.BooleanValue) {
      out.append(((JsonValue.BooleanValue) value).value() ? "true" : "false");
    } else if (value instanceof JsonValue.StringValue) {
      out.append(spell(((JsonValue.StringValue) value).value()));
    } else if (value instanceof JsonValue.NumberValue) {
      out.append(NumberText.spell(((JsonValue.NumberValue) value).value()));
    } else if (value instanceof JsonValue.ArrayValue) {
      List<JsonValue> items = ((JsonValue.ArrayValue) value).items();
      if (items.isEmpty()) {
        out.append("[]");
        return;
      }
      out.append('[');
      for (int i = 0; i < items.size(); i += 1) {
        if (i > 0) {
          out.append(',');
        }
        newline(out, depth + 1);
        render(out, items.get(i), depth + 1);
      }
      newline(out, depth);
      out.append(']');
    } else {
      JsonValue.ObjectValue object = (JsonValue.ObjectValue) value;
      List<String> keys = object.sortedNames();
      if (keys.isEmpty()) {
        out.append("{}");
        return;
      }
      out.append('{');
      for (int i = 0; i < keys.size(); i += 1) {
        if (i > 0) {
          out.append(',');
        }
        newline(out, depth + 1);
        out.append(spell(keys.get(i))).append(": ");
        render(out, object.members().get(keys.get(i)), depth + 1);
      }
      newline(out, depth);
      out.append('}');
    }
  }

  private static void newline(StringBuilder out, int depth) {
    out.append('\n');
    for (int i = 0; i < depth; i += 1) {
      out.append("  ");
    }
  }

  /** A string as the format writes it; half of a surrogate pair has no place in a description. */
  private static String spell(String text) {
    if (JsonStrings.hasLoneSurrogate(text)) {
      throw new IllegalArgumentException("a description holds no half of a surrogate pair: " + JsonStrings.quote(text));
    }
    return JsonStrings.quote(text);
  }

  private static JsonValue string(String text) {
    return new JsonValue.StringValue(text);
  }

  private static JsonValue object(Map<String, JsonValue> members) {
    return new JsonValue.ObjectValue(members);
  }

  private static List<String> sorted(List<String> texts) {
    List<String> out = new ArrayList<>(texts);
    out.sort(JsonStrings::compare);
    return out;
  }

  private static JsonValue strings(List<String> texts) {
    List<JsonValue> out = new ArrayList<>();
    for (String text : texts) {
      out.add(string(text));
    }
    return new JsonValue.ArrayValue(out);
  }

  /** The type keyword: the base name, or the base name and {@code "null"}, in that order. */
  private static JsonValue typeKeyword(String base, boolean nullable) {
    return nullable ? new JsonValue.ArrayValue(List.of(string(base), string("null"))) : string(base);
  }

  /** The JSON object of a type ({@code wire/interface.md} §4), the pairs in their fixed order. */
  static JsonValue typeJson(Type schema) {
    Map<String, JsonValue> members = new LinkedHashMap<>();
    if (schema instanceof Type.Ref) {
      Type.Ref ref = (Type.Ref) schema;
      members.put("$ref", string("#/$defs/" + ref.name()));
      if (!ref.nullable()) {
        return object(members);
      }
      Map<String, JsonValue> nullType = new LinkedHashMap<>();
      nullType.put("type", string("null"));
      Map<String, JsonValue> anyOf = new LinkedHashMap<>();
      anyOf.put("anyOf", new JsonValue.ArrayValue(List.of(object(members), object(nullType))));
      return object(anyOf);
    }
    if (schema instanceof Type.ListOf) {
      members.put("items", typeJson(((Type.ListOf) schema).items()));
      members.put("type", typeKeyword("array", schema.nullable()));
      return object(members);
    }
    if (schema instanceof Type.MapOf) {
      members.put("additionalProperties", typeJson(((Type.MapOf) schema).values()));
      members.put("type", typeKeyword("object", schema.nullable()));
      return object(members);
    }
    ScalarKind kind = ((Type.Scalar) schema).kind();
    if (kind == ScalarKind.BYTES) {
      members.put("contentEncoding", string("base64"));
    }
    members.put("type", typeKeyword(kind.jsonType(), schema.nullable()));
    return object(members);
  }

  private static JsonValue namedJson(NamedType named) {
    Map<String, JsonValue> members = new LinkedHashMap<>();
    if (named instanceof NamedType.Enumeration) {
      members.put("enum", strings(sorted(((NamedType.Enumeration) named).values())));
      members.put("type", string("string"));
      return object(members);
    }
    List<NamedType.Field> fields = ((NamedType.Struct) named).fields();
    Map<String, JsonValue> properties = new LinkedHashMap<>();
    List<String> required = new ArrayList<>();
    for (NamedType.Field field : fields) {
      properties.put(field.name(), typeJson(field.schema()));
      if (field.required()) {
        required.add(field.name());
      }
    }
    members.put("additionalProperties", JsonValue.BooleanValue.FALSE);
    members.put("properties", object(properties));
    members.put("type", string("object"));
    if (!required.isEmpty()) {
      members.put("required", strings(sorted(required)));
    }
    return object(members);
  }

  private static JsonValue errorJson(DeclaredError declared) {
    Map<String, JsonValue> members = new LinkedHashMap<>();
    declared.details().ifPresent(details -> members.put("details", typeJson(details)));
    return object(members);
  }

  private static JsonValue paramJson(Param param) {
    Map<String, JsonValue> members = new LinkedHashMap<>();
    members.put("name", string(param.name()));
    members.put("schema", typeJson(param.schema()));
    param.defaultValue().ifPresent(value -> members.put("default", value));
    return object(members);
  }

  private static JsonValue methodJson(Method method) {
    Map<String, JsonValue> members = new LinkedHashMap<>();
    members.put("name", string(method.name()));
    List<JsonValue> params = new ArrayList<>();
    for (Param param : method.params()) {
      params.add(paramJson(param));
    }
    members.put("params", new JsonValue.ArrayValue(params));
    method.result().ifPresent(result -> members.put("result", typeJson(result)));
    if (!method.errors().isEmpty()) {
      members.put("errors", strings(sorted(method.errors())));
    }
    return object(members);
  }

  /** The JSON value of a description, every empty member left out, methods sorted by name. */
  static JsonValue descriptionJson(Description description) {
    Map<String, JsonValue> members = new LinkedHashMap<>();
    members.put("format", string(Description.FORMAT));
    List<Method> methods = new ArrayList<>(description.methods());
    methods.sort((a, b) -> JsonStrings.compare(a.name(), b.name()));
    List<JsonValue> methodValues = new ArrayList<>();
    for (Method method : methods) {
      methodValues.add(methodJson(method));
    }
    members.put("methods", new JsonValue.ArrayValue(methodValues));
    members.put("name", string(description.name()));
    members.put("schemaVersion", string(Description.SCHEMA_VERSION));
    members.put("version", string(description.version()));
    if (!description.errors().isEmpty()) {
      Map<String, JsonValue> errors = new LinkedHashMap<>();
      description.errors().forEach((name, declared) -> errors.put(name, errorJson(declared)));
      members.put("errors", object(errors));
    }
    if (!description.types().isEmpty()) {
      Map<String, JsonValue> types = new LinkedHashMap<>();
      description.types().forEach((name, named) -> types.put(name, namedJson(named)));
      members.put("$defs", object(types));
    }
    return object(members);
  }
}

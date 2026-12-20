package caravan.rpc.description;

import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.json.JsonValue;
import java.util.ArrayList;
import java.util.IdentityHashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * Step 3 of reading: the structure ({@code wire/interface.md} §3, §4, §12, §13; {@code
 * schema/interface.json}).
 *
 * <p>Turns the JSON value of a file already in the accepted form into the model, refusing with the
 * step's rules what the schema refuses, the version grammar in full included. What only step 4
 * can judge is kept beside the model, with where each value was stated.
 */
final class StructureStep {
  private StructureStep() {}

  private static final String REF_PREFIX = "#/$defs/";
  private static final List<String> TOP_MEMBERS = List.of("$defs", "errors", "format", "methods", "name", "schemaVersion", "version");
  private static final List<String> TOP_REQUIRED = List.of("format", "methods", "name", "schemaVersion", "version");
  private static final List<String> METHOD_MEMBERS = List.of("errors", "name", "params", "result");
  private static final List<String> PARAM_MEMBERS = List.of("default", "name", "schema");
  private static final List<String> ERROR_MEMBERS = List.of("details");
  private static final List<String> STRUCT_MEMBERS = List.of("additionalProperties", "properties", "required", "type");
  private static final List<String> ENUM_MEMBERS = List.of("enum", "type");

  private static final Pattern TYPE_NAME = Pattern.compile("[A-Z][A-Za-z0-9]*");
  private static final Pattern MEMBER_NAME = Pattern.compile("[a-z][a-z0-9_]*");
  private static final Pattern VERSION = Pattern.compile("(0|[1-9][0-9]{0,15})\\.(0|[1-9][0-9]{0,15})\\.(0|[1-9][0-9]{0,15})");
  private static final long MAX_SAFE_INTEGER = 9007199254740991L;

  /** An interface, declared-error or named-type name: {@code ^[A-Z][A-Za-z0-9]*$}. */
  static boolean isTypeName(String text) {
    return TYPE_NAME.matcher(text).matches();
  }

  /** A method, parameter or struct-field name: {@code ^[a-z][a-z0-9_]*$}. */
  static boolean isMemberName(String text) {
    return MEMBER_NAME.matcher(text).matches();
  }

  /**
   * {@code M.n.p} ({@code wire/interface.md} §8): three components of ASCII digits, no leading
   * zero on a component of more than one digit, each at most 9007199254740991.
   */
  static boolean isVersion(String text) {
    java.util.regex.Matcher match = VERSION.matcher(text);
    if (!match.matches()) {
      return false;
    }
    for (int i = 1; i <= 3; i += 1) {
      if (Long.parseLong(match.group(i)) > MAX_SAFE_INTEGER) {
        return false;
      }
    }
    return true;
  }

  /** A {@code required} entry naming no field: its struct, the entry, its offset. */
  record UnknownRequired(String struct, String entry, int offset) {}

  /** The model of a file, with what step 4 needs to know about where things are. */
  record Located(
      Description description,
      byte[] bytes,
      IdentityHashMap<Object, Integer> offsets,
      List<UnknownRequired> unknownRequired,
      IdentityHashMap<Param, Integer> defaultOffsets) {
    /** The offset of the value that stated {@code value}, or 0. */
    int offsetOf(Object value) {
      Integer offset = offsets.get(value);
      return offset == null ? 0 : offset;
    }
  }

  /** Step 3: the model of {@code root}. */
  static Located build(byte[] bytes, JsonNode root) {
    Builder builder = new Builder(bytes);
    Description description = builder.description(root);
    return new Located(description, bytes, builder.offsets, List.copyOf(builder.unknownRequired), builder.defaultOffsets);
  }

  private static String kindName(JsonNode node) {
    if (node instanceof JsonNode.LiteralNode) {
      return ((JsonNode.LiteralNode) node).literal() == JsonNode.Literal.NULL ? "null" : "a boolean";
    }
    if (node instanceof JsonNode.ObjectNode) {
      return "an object";
    }
    if (node instanceof JsonNode.ArrayNode) {
      return "a list";
    }
    if (node instanceof JsonNode.StringNode) {
      return "a string";
    }
    return "a number";
  }

  private static boolean isString(JsonNode node, String text) {
    return FormStep.isString(node, text);
  }

  private static final class Builder {
    final IdentityHashMap<Object, Integer> offsets = new IdentityHashMap<>();
    final List<UnknownRequired> unknownRequired = new ArrayList<>();
    final IdentityHashMap<Param, Integer> defaultOffsets = new IdentityHashMap<>();
    private final byte[] bytes;

    Builder(byte[] bytes) {
      this.bytes = bytes;
    }

    // ----- diagnostics -----

    private DescriptionException fail(JsonNode node, Rule rule, String expected, String message) {
      return Faults.at(bytes, node.start(), rule, expected, message);
    }

    private JsonNode.ObjectNode wantObject(JsonNode node, String what) {
      if (!(node instanceof JsonNode.ObjectNode)) {
        throw fail(node, Rule.MEMBER_TYPE, "an object", what + " is an object, not " + kindName(node));
      }
      return (JsonNode.ObjectNode) node;
    }

    private JsonNode.ArrayNode wantList(JsonNode node, String what) {
      if (!(node instanceof JsonNode.ArrayNode)) {
        throw fail(node, Rule.MEMBER_TYPE, "a list", what + " is a list, not " + kindName(node));
      }
      return (JsonNode.ArrayNode) node;
    }

    private String wantString(JsonNode node, String what) {
      if (!(node instanceof JsonNode.StringNode)) {
        throw fail(node, Rule.MEMBER_TYPE, "a string", what + " is a string, not " + kindName(node));
      }
      return ((JsonNode.StringNode) node).value();
    }

    /** The members of an object, refusing one the format does not define here, or a missing one. */
    private Map<String, JsonNode> members(JsonNode.ObjectNode node, List<String> allowed, List<String> required, String what) {
      Map<String, JsonNode> found = new LinkedHashMap<>();
      for (JsonNode.Member m : node.members()) {
        String key = m.key().value();
        if (!allowed.contains(key)) {
          List<String> spelled = new ArrayList<>();
          for (String name : allowed) {
            spelled.add(JsonStrings.quote(name));
          }
          throw fail(
              m.key(),
              Rule.UNKNOWN_MEMBER,
              "one of " + String.join(", ", spelled),
              what + " has no member " + JsonStrings.quote(key) + "; remove it");
        }
        found.put(key, m.value());
      }
      for (String key : required) {
        if (!found.containsKey(key)) {
          throw fail(node, Rule.MISSING_MEMBER, JsonStrings.quote(key), what + " needs a member " + JsonStrings.quote(key) + "; add it");
        }
      }
      return found;
    }

    private String typeName(JsonNode node, String what) {
      String text = wantString(node, what);
      if (!isTypeName(text)) {
        throw fail(
            node,
            Rule.NAME_PATTERN,
            "^[A-Z][A-Za-z0-9]*$",
            what + " " + JsonStrings.quote(text) + " does not match ^[A-Z][A-Za-z0-9]*$; rename it");
      }
      return text;
    }

    private String memberName(JsonNode node, String what) {
      String text = wantString(node, what);
      if (!isMemberName(text)) {
        throw fail(
            node,
            Rule.NAME_PATTERN,
            "^[a-z][a-z0-9_]*$",
            what + " " + JsonStrings.quote(text) + " does not match ^[a-z][a-z0-9_]*$; rename it");
      }
      return text;
    }

    private <T> T note(T value, JsonNode node) {
      offsets.put(value, node.start());
      return value;
    }

    // ----- the top level -----

    Description description(JsonNode root) {
      JsonNode.ObjectNode object = wantObject(root, "the description");
      Map<String, JsonNode> top = members(object, TOP_MEMBERS, TOP_REQUIRED, "the description");
      String[][] constants = {{"format", Description.FORMAT}, {"schemaVersion", Description.SCHEMA_VERSION}};
      for (String[] constant : constants) {
        JsonNode node = top.get(constant[0]);
        if (!isString(node, constant[1])) {
          throw fail(
              node,
              Rule.FORMAT_VALUE,
              JsonStrings.quote(constant[1]),
              JsonStrings.quote(constant[0]) + " is " + JsonStrings.quote(constant[1]) + " in this format; write that");
        }
      }
      String name = typeName(top.get("name"), "the interface name");
      JsonNode versionNode = top.get("version");
      String version = wantString(versionNode, "\"version\"");
      if (!isVersion(version)) {
        throw fail(
            versionNode,
            Rule.VERSION_GRAMMAR,
            "M.n.p",
            "\"version\" "
                + JsonStrings.quote(version)
                + " is not M.n.p: three components of ASCII digits, "
                + "no leading zero on a component of more than one digit, each at most 9007199254740991");
      }

      Map<String, NamedType> types = new LinkedHashMap<>();
      JsonNode defs = top.get("$defs");
      if (defs != null) {
        for (JsonNode.Member m : wantObject(defs, "\"$defs\"").members()) {
          String typeName = typeName(m.key(), "a named type name");
          types.put(typeName, note(namedType(m.value(), typeName), m.key()));
        }
      }

      Map<String, DeclaredError> errors = new LinkedHashMap<>();
      JsonNode errorsNode = top.get("errors");
      if (errorsNode != null) {
        for (JsonNode.Member m : wantObject(errorsNode, "the top-level \"errors\"").members()) {
          String errorName = typeName(m.key(), "a declared error name");
          errors.put(errorName, note(declaredError(m.value(), errorName), m.key()));
        }
      }

      List<Method> methods = new ArrayList<>();
      for (JsonNode item : wantList(top.get("methods"), "\"methods\"").items()) {
        methods.add(method(item));
      }
      return new Description(name, version, methods, errors, types);
    }

    // ----- methods -----

    private Method method(JsonNode node) {
      JsonNode.ObjectNode object = wantObject(node, "a method");
      Map<String, JsonNode> found = members(object, METHOD_MEMBERS, List.of("name", "params"), "a method");
      String name = memberName(found.get("name"), "the method name");
      String where = "method " + name;
      List<Param> params = new ArrayList<>();
      for (JsonNode item : wantList(found.get("params"), "\"params\" of " + where).items()) {
        params.add(param(item, where));
      }
      JsonNode resultNode = found.get("result");
      JsonNode errorsNode = found.get("errors");
      List<String> errors = new ArrayList<>();
      if (errorsNode != null) {
        for (JsonNode item : wantList(errorsNode, "\"errors\" of " + where).items()) {
          errors.add(typeName(item, "an error of " + where));
        }
      }
      Optional<Type> result = resultNode == null ? Optional.empty() : Optional.of(typeOf(resultNode, "the result of " + where));
      return note(new Method(name, params, result, errors), node);
    }

    private Param param(JsonNode node, String where) {
      JsonNode.ObjectNode object = wantObject(node, "a parameter of " + where);
      Map<String, JsonNode> found = members(object, PARAM_MEMBERS, List.of("name", "schema"), "a parameter of " + where);
      String name = memberName(found.get("name"), "a parameter name of " + where);
      Type schema = typeOf(found.get("schema"), "parameter " + name + " of " + where);
      JsonNode defaultNode = found.get("default");
      Optional<JsonValue> defaultValue = defaultNode == null ? Optional.empty() : Optional.of(defaultNode.toValue());
      Param param = new Param(name, schema, defaultValue);
      if (defaultNode != null) {
        defaultOffsets.put(param, defaultNode.start());
      }
      return note(param, node);
    }

    // ----- declared errors and named types -----

    private DeclaredError declaredError(JsonNode node, String name) {
      JsonNode.ObjectNode object = wantObject(node, "declared error " + name);
      Map<String, JsonNode> found = members(object, ERROR_MEMBERS, List.of(), "declared error " + name);
      JsonNode details = found.get("details");
      if (details == null) {
        return DeclaredError.withoutDetails();
      }
      if (details instanceof JsonNode.ObjectNode) {
        JsonNode.ObjectNode detailsObject = (JsonNode.ObjectNode) details;
        JsonNode typeNode = FormStep.member(detailsObject, "type");
        if (FormStep.member(detailsObject, "anyOf") != null || typeNode instanceof JsonNode.ArrayNode) {
          throw fail(
              details,
              Rule.NULLABLE_DETAILS,
              "a details type that is not nullable",
              "the details of " + name + " are nullable, but details null means no details; declare a type that is not nullable");
        }
      }
      return new DeclaredError(Optional.of(typeOf(details, "the details of " + name)));
    }

    private NamedType namedType(JsonNode node, String name) {
      String what = "named type " + name;
      if (!(node instanceof JsonNode.ObjectNode)) {
        throw fail(node, Rule.NAMED_TYPE_SHAPE, "a struct or an enum", what + " is a closed struct or a string enum");
      }
      JsonNode.ObjectNode object = (JsonNode.ObjectNode) node;
      Set<String> keys = keysOf(object);
      JsonNode typeNode = FormStep.member(object, "type");
      if (keys.contains("enum") || isString(typeNode, "string")) {
        Map<String, JsonNode> found = members(object, ENUM_MEMBERS, List.of("enum", "type"), what);
        JsonNode.ArrayNode valuesNode = wantList(found.get("enum"), "\"enum\" of " + what);
        if (valuesNode.items().isEmpty()) {
          throw fail(valuesNode, Rule.NAMED_TYPE_SHAPE, "a list of strings", "\"enum\" of " + what + " is a non-empty list");
        }
        List<String> values = new ArrayList<>();
        for (JsonNode item : valuesNode.items()) {
          if (!(item instanceof JsonNode.StringNode)) {
            throw fail(item, Rule.NAMED_TYPE_SHAPE, "a string", "the values of " + what + " are strings");
          }
          values.add(((JsonNode.StringNode) item).value());
        }
        JsonNode kind = found.get("type");
        if (!isString(kind, "string")) {
          throw fail(kind, Rule.NAMED_TYPE_SHAPE, "\"string\"", "the \"type\" of enum " + name + " is \"string\"");
        }
        return new NamedType.Enumeration(values);
      }
      if (keys.contains("properties") || keys.contains("additionalProperties") || isString(typeNode, "object")) {
        Map<String, JsonNode> found = members(object, STRUCT_MEMBERS, List.of("additionalProperties", "properties", "type"), what);
        JsonNode closed = found.get("additionalProperties");
        if (!(closed instanceof JsonNode.LiteralNode && ((JsonNode.LiteralNode) closed).literal() == JsonNode.Literal.FALSE)) {
          throw fail(closed, Rule.NAMED_TYPE_SHAPE, "false", "struct " + name + " is closed: write \"additionalProperties\": false");
        }
        JsonNode kind = found.get("type");
        if (!isString(kind, "object")) {
          throw fail(kind, Rule.NAMED_TYPE_SHAPE, "\"object\"", "the \"type\" of struct " + name + " is \"object\"");
        }
        JsonNode.ObjectNode properties = wantObject(found.get("properties"), "\"properties\" of " + what);
        Set<String> required = new LinkedHashSet<>();
        JsonNode requiredNode = found.get("required");
        if (requiredNode != null) {
          for (JsonNode item : wantList(requiredNode, "\"required\" of " + what).items()) {
            String entry = memberName(item, "a required field of " + what);
            required.add(entry);
            if (FormStep.member(properties, entry) == null) {
              unknownRequired.add(new UnknownRequired(name, entry, item.start()));
            }
          }
        }
        List<NamedType.Field> fields = new ArrayList<>();
        for (JsonNode.Member m : properties.members()) {
          String fieldName = memberName(m.key(), "a field name of " + what);
          Type schema = typeOf(m.value(), "field " + fieldName + " of " + what);
          fields.add(note(new NamedType.Field(fieldName, schema, required.contains(fieldName)), m.key()));
        }
        return new NamedType.Struct(fields);
      }
      throw fail(node, Rule.NAMED_TYPE_SHAPE, "a struct or an enum", what + " is a closed struct or a string enum");
    }

    // ----- types -----

    private DescriptionException shape(JsonNode node, String what, String detail) {
      return fail(node, Rule.TYPE_SHAPE, "a type", what + " is not a type of this format: " + detail);
    }

    private Type reference(JsonNode node, String what, boolean nullable) {
      // A "$ref" is recognized by its key, so a value that is not a string is a value of the
      // wrong JSON type, as anywhere else.
      String text = wantString(node, "the \"$ref\" of " + what);
      String name = text.startsWith(REF_PREFIX) ? text.substring(REF_PREFIX.length()) : "";
      if (!isTypeName(name)) {
        throw fail(
            node,
            Rule.NAME_PATTERN,
            "#/$defs/<Name>",
            "the reference " + JsonStrings.quote(text) + " of " + what + " is not #/$defs/<Name>; refer to a named type");
      }
      return note(new Type.Ref(name, nullable), node);
    }

    private static Set<String> keysOf(JsonNode.ObjectNode node) {
      Set<String> keys = new LinkedHashSet<>();
      for (JsonNode.Member m : node.members()) {
        keys.add(m.key().value());
      }
      return keys;
    }

    private static boolean only(Set<String> keys, String... allowed) {
      if (keys.size() != allowed.length) {
        return false;
      }
      for (String key : allowed) {
        if (!keys.contains(key)) {
          return false;
        }
      }
      return true;
    }

    private Type typeOf(JsonNode node, String what) {
      if (!(node instanceof JsonNode.ObjectNode)) {
        throw shape(node, what, "a type is an object, not " + kindName(node));
      }
      JsonNode.ObjectNode object = (JsonNode.ObjectNode) node;
      Set<String> keys = keysOf(object);
      if (keys.contains("anyOf")) {
        if (!only(keys, "anyOf")) {
          throw shape(node, what, "\"anyOf\" stands alone");
        }
        JsonNode pair = FormStep.member(object, "anyOf");
        if (!(pair instanceof JsonNode.ArrayNode) || ((JsonNode.ArrayNode) pair).items().size() != 2) {
          throw shape(pair, what, "\"anyOf\" is a reference and {\"type\": \"null\"}");
        }
        JsonNode first = ((JsonNode.ArrayNode) pair).items().get(0);
        JsonNode second = ((JsonNode.ArrayNode) pair).items().get(1);
        if (!(first instanceof JsonNode.ObjectNode)
            || ((JsonNode.ObjectNode) first).members().size() != 1
            || !((JsonNode.ObjectNode) first).members().get(0).key().value().equals("$ref")) {
          throw shape(first, what, "the first entry of \"anyOf\" is a reference");
        }
        if (!FormStep.isNullType(second)) {
          throw shape(second, what, "the second entry of \"anyOf\" is {\"type\": \"null\"}");
        }
        return reference(((JsonNode.ObjectNode) first).members().get(0).value(), what, true);
      }
      if (keys.contains("$ref")) {
        if (!only(keys, "$ref")) {
          throw shape(node, what, "\"$ref\" stands alone");
        }
        return reference(FormStep.member(object, "$ref"), what, false);
      }
      JsonNode typeNode = FormStep.member(object, "type");
      JsonNode additional = FormStep.member(object, "additionalProperties");
      // "properties", "enum" and "additionalProperties": false each mark a struct or an enum
      // written in place: only a struct says it is closed with false, so the marker is enough
      // even when "type" is absent or is not "object".
      boolean closedMarker = additional instanceof JsonNode.LiteralNode && ((JsonNode.LiteralNode) additional).literal() == JsonNode.Literal.FALSE;
      if (keys.contains("enum") || keys.contains("properties") || closedMarker) {
        throw fail(
            node,
            Rule.INLINE_NAMED_TYPE,
            "{\"$ref\": \"#/$defs/<Name>\"}",
            what + " writes a struct or an enum in place; declare it in \"$defs\" and refer to it");
      }
      if (typeNode == null) {
        throw shape(node, what, "a type has \"type\", \"$ref\" or \"anyOf\"");
      }
      String base;
      boolean nullable = false;
      if (typeNode instanceof JsonNode.StringNode) {
        base = ((JsonNode.StringNode) typeNode).value();
      } else if (typeNode instanceof JsonNode.ArrayNode
          && ((JsonNode.ArrayNode) typeNode).items().size() == 2
          && ((JsonNode.ArrayNode) typeNode).items().get(0) instanceof JsonNode.StringNode
          && isString(((JsonNode.ArrayNode) typeNode).items().get(1), "null")) {
        base = ((JsonNode.StringNode) ((JsonNode.ArrayNode) typeNode).items().get(0)).value();
        nullable = true;
      } else {
        throw shape(typeNode, what, "\"type\" is a type name, or a type name and \"null\"");
      }
      switch (base) {
        case "boolean":
        case "integer":
        case "number":
        case "string":
          if (base.equals("string") && keys.contains("contentEncoding")) {
            if (!only(keys, "contentEncoding", "type")) {
              throw shape(node, what, "bytes are written with contentEncoding and type only");
            }
            JsonNode encoding = FormStep.member(object, "contentEncoding");
            if (!isString(encoding, "base64")) {
              throw shape(encoding, what, "the only encoding is \"base64\"");
            }
            return new Type.Scalar(ScalarKind.BYTES, nullable);
          }
          if (!only(keys, "type")) {
            List<String> extra = new ArrayList<>(keys);
            extra.remove("type");
            extra.sort(JsonStrings::compare);
            throw shape(node, what, base + " takes no " + JsonStrings.quote(extra.get(0)));
          }
          return new Type.Scalar(scalar(base), nullable);
        case "array":
          if (!only(keys, "items", "type")) {
            throw shape(node, what, "a list is written with \"items\" and \"type\" only");
          }
          return new Type.ListOf(typeOf(FormStep.member(object, "items"), "the items of " + what), nullable);
        case "object":
          if (!only(keys, "additionalProperties", "type")) {
            throw shape(node, what, "a map is written with \"additionalProperties\" and \"type\" only");
          }
          return new Type.MapOf(typeOf(additional, "the values of " + what), nullable);
        default:
          throw shape(typeNode, what, JsonStrings.quote(base) + " is not a type name of this format");
      }
    }

    private static ScalarKind scalar(String base) {
      switch (base) {
        case "boolean":
          return ScalarKind.BOOLEAN;
        case "integer":
          return ScalarKind.INTEGER;
        case "number":
          return ScalarKind.NUMBER;
        default:
          return ScalarKind.STRING;
      }
    }
  }
}

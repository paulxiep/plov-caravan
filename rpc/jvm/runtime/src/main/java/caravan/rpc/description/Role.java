package caravan.rpc.description;

/**
 * What a value is by its position in the file ({@code wire/interface.md} §12). Which lists are
 * sorted, which members are left out when empty and where the two fixed pairs are is decided by
 * the path from the top-level object, not by the value's shape, so it is known before the
 * structure is checked.
 */
enum Role {
  /** A position the format does not define. */
  OTHER,
  /** The top-level object. */
  ROOT,
  /** The top-level {@code "methods"}. */
  METHODS,
  /** One method. */
  METHOD,
  /** A method's {@code "errors"}. */
  METHOD_ERRORS,
  /** A method's {@code "params"}. */
  PARAMS,
  /** One parameter. */
  PARAM,
  /** A parameter's {@code "default"} and everything in it: data. */
  DEFAULT,
  /** The top-level {@code "$defs"}. */
  DEFS,
  /** One {@code "$defs"} entry. */
  DEF,
  /** {@code "required"} in a {@code "$defs"} entry. */
  DEF_REQUIRED,
  /** {@code "enum"} in a {@code "$defs"} entry. */
  DEF_ENUM,
  /** The top-level {@code "errors"}. */
  ERRORS,
  /** One declared error. */
  ERROR,
  /** A type: a schema, a result, details, items, a map's values, a field. */
  TYPE,
  /** A struct's {@code "properties"}, keyed by field name. */
  PROPERTIES,
  /** The {@code "type"} member of a type or of a {@code "$defs"} entry. */
  TYPE_KEYWORD,
  /** The {@code "anyOf"} member of a type. */
  ANY_OF;

  /** For a member left out when empty, the kind of its empty value. */
  enum Empty {
    NONE,
    OBJECT,
    ARRAY
  }

  /** The role of the value of member {@code key} of an object in this role. */
  Role member(String key) {
    switch (this) {
      case ROOT:
        switch (key) {
          case "methods":
            return METHODS;
          case "$defs":
            return DEFS;
          case "errors":
            return ERRORS;
          default:
            return OTHER;
        }
      case METHOD:
        switch (key) {
          case "errors":
            return METHOD_ERRORS;
          case "params":
            return PARAMS;
          case "result":
            return TYPE;
          default:
            return OTHER;
        }
      case PARAM:
        switch (key) {
          case "default":
            return DEFAULT;
          case "schema":
            return TYPE;
          default:
            return OTHER;
        }
      case DEF:
        switch (key) {
          case "required":
            return DEF_REQUIRED;
          case "enum":
            return DEF_ENUM;
          case "properties":
            return PROPERTIES;
          case "type":
            return TYPE_KEYWORD;
          default:
            return OTHER;
        }
      case ERROR:
        return key.equals("details") ? TYPE : OTHER;
      case TYPE:
        switch (key) {
          case "items":
          case "additionalProperties":
            return TYPE;
          case "anyOf":
            return ANY_OF;
          case "properties":
            return PROPERTIES;
          case "type":
            return TYPE_KEYWORD;
          default:
            return OTHER;
        }
      case DEFAULT:
        return DEFAULT;
      case DEFS:
        return DEF;
      case ERRORS:
        return ERROR;
      case PROPERTIES:
        return TYPE;
      default:
        return OTHER;
    }
  }

  /** The role of an element of a list in this role. */
  Role element() {
    switch (this) {
      case METHODS:
        return METHOD;
      case PARAMS:
        return PARAM;
      case ANY_OF:
        return TYPE;
      case DEFAULT:
        return DEFAULT;
      default:
        return OTHER;
    }
  }

  /** A sorted list of strings, in which two equal entries are refused. */
  boolean isSortedStrings() {
    return this == METHOD_ERRORS || this == DEF_REQUIRED || this == DEF_ENUM;
  }

  /** A list the accepted form sorts: the methods by name, or a sorted list of strings. */
  boolean isSortedList() {
    return this == METHODS || isSortedStrings();
  }

  /** For member {@code key} of an object in this role, the kind of empty value the accepted form leaves out. */
  Empty omittedWhenEmpty(String key) {
    if (this == ROOT && (key.equals("errors") || key.equals("$defs"))) {
      return Empty.OBJECT;
    }
    if ((this == METHOD && key.equals("errors")) || (this == DEF && key.equals("required"))) {
      return Empty.ARRAY;
    }
    return Empty.NONE;
  }

  /** One of the two fixed pairs: a nullable {@code "type"} list, or a nullable reference's {@code "anyOf"}. */
  boolean isPair() {
    return this == TYPE_KEYWORD || this == ANY_OF;
  }
}

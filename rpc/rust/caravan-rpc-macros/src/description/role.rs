//! What a value is by its position in the file (`wire/interface.md` §12).
//!
//! A reader knows, before it checks structure, which lists are sorted, which
//! members are left out when empty and where the two fixed pairs are: each is
//! decided by the path from the top-level object, not by the value's shape.

use super::json::{Id, Kind, Tree};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Role {
    /// A position this format does not define.
    Other,
    /// The top-level object.
    Root,
    /// The top-level `methods`.
    Methods,
    /// One method.
    Method,
    /// A method's `errors`.
    MethodErrors,
    /// A method's `params`.
    Params,
    /// One parameter.
    Param,
    /// A parameter's `default` and everything in it: data.
    Default,
    /// The top-level `$defs`.
    Defs,
    /// One `$defs` entry.
    Def,
    /// `required` in a `$defs` entry.
    DefRequired,
    /// `enum` in a `$defs` entry.
    DefEnum,
    /// The top-level `errors`.
    Errors,
    /// One declared error.
    Error,
    /// A type: a parameter's schema, a result, details, items, a map's
    /// values, a field.
    Type,
    /// A struct's `properties`, keyed by field name.
    Properties,
    /// The `type` member of a type or of a `$defs` entry.
    TypeKeyword,
    /// The `anyOf` member of a type.
    AnyOf,
}

impl Role {
    /// The role of the value of member `key` of an object in this role.
    pub(super) fn member(self, key: &str) -> Role {
        match (self, key) {
            (Role::Root, "methods") => Role::Methods,
            (Role::Root, "$defs") => Role::Defs,
            (Role::Root, "errors") => Role::Errors,
            (Role::Method, "errors") => Role::MethodErrors,
            (Role::Method, "params") => Role::Params,
            (Role::Method, "result") => Role::Type,
            (Role::Param, "default") => Role::Default,
            (Role::Param, "schema") => Role::Type,
            (Role::Default, _) => Role::Default,
            (Role::Defs, _) => Role::Def,
            (Role::Def, "required") => Role::DefRequired,
            (Role::Def, "enum") => Role::DefEnum,
            (Role::Def, "properties") => Role::Properties,
            (Role::Def, "type") => Role::TypeKeyword,
            (Role::Errors, _) => Role::Error,
            (Role::Error, "details") => Role::Type,
            (Role::Properties, _) => Role::Type,
            (Role::Type, "items" | "additionalProperties") => Role::Type,
            (Role::Type, "anyOf") => Role::AnyOf,
            (Role::Type, "properties") => Role::Properties,
            (Role::Type, "type") => Role::TypeKeyword,
            _ => Role::Other,
        }
    }

    /// The role of an element of a list in this role.
    pub(super) fn element(self) -> Role {
        match self {
            Role::Methods => Role::Method,
            Role::Params => Role::Param,
            Role::AnyOf => Role::Type,
            Role::Default => Role::Default,
            _ => Role::Other,
        }
    }

    /// Whether a list in this role is a sorted list of strings, in which two
    /// equal entries are refused.
    pub(super) fn sorted_strings(self) -> bool {
        matches!(self, Role::MethodErrors | Role::DefRequired | Role::DefEnum)
    }

    /// Whether member `key`, with value `value`, of an object in this role is
    /// an empty member the accepted form leaves out.
    pub(super) fn omitted_when_empty(self, tree: &Tree<'_>, key: &str, value: Id) -> bool {
        let node = tree.node(value);
        match (self, key) {
            (Role::Root, "errors" | "$defs") => {
                node.kind == Kind::Object && node.members.is_empty()
            }
            (Role::Method, "errors") | (Role::Def, "required") => {
                node.kind == Kind::Array && node.items.is_empty()
            }
            _ => false,
        }
    }

    /// Whether member `key`, with value `value`, of an object in this role is
    /// a method's `result` written as `{"type": "null"}`.
    pub(super) fn void_result(self, tree: &Tree<'_>, key: &str, value: Id) -> bool {
        self == Role::Method && key == "result" && is_null_type(tree, value)
    }

    /// Whether `list`, in this role, is one of the two fixed pairs written
    /// with its null entry first.
    pub(super) fn pair_swapped(self, tree: &Tree<'_>, list: Id) -> bool {
        let node = tree.node(list);
        if node.kind != Kind::Array || node.items.len() != 2 {
            return false;
        }
        let (first, second) = (node.items[0], node.items[1]);
        match self {
            Role::TypeKeyword => tree.is_string(first, "null") && !tree.is_string(second, "null"),
            Role::AnyOf => is_null_type(tree, first) && !is_null_type(tree, second),
            _ => false,
        }
    }
}

/// Whether `id` is `{"type": "null"}`: the null entry of a nullable
/// reference, or a void result.
pub(super) fn is_null_type(tree: &Tree<'_>, id: Id) -> bool {
    let node = tree.node(id);
    node.kind == Kind::Object
        && node.members.len() == 1
        && tree.node(node.members[0].key).text == "type"
        && tree.is_string(node.members[0].value, "null")
}

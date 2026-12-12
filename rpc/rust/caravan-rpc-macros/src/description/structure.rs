//! Step 3 of reading: the structure (`wire/interface.md` §3, §4, §8, §13;
//! `schema/interface.json`).
//!
//! Builds the description from a value already in the accepted form,
//! refusing with the step's rules what `schema/interface.json` refuses, the
//! version grammar in full included. Members are visited in the file's
//! (sorted) order and the first fault is reported. The result keeps, beside
//! the description, where each name, reference and default sits, for step 4.
//!
//! A type is read by recursion over its nesting, which step 1 bounds at 256.

use super::json::{Id, Kind, Tree};
use super::model;
use super::{Fault, fault, rule, text};

const FORMAT: &str = "build.caravanserai.interface";
const SCHEMA_VERSION: &str = "0.1.0";
const TYPE_NAME_PATTERN: &str = "^[A-Z][A-Za-z0-9]*$";
const MEMBER_NAME_PATTERN: &str = "^[a-z][a-z0-9_]*$";
const REF_PREFIX: &str = "#/$defs/";

/// The largest version component, 2^53 − 1.
pub(super) const MAX_VERSION_COMPONENT: u64 = 9_007_199_254_740_991;

/// An interface, a declared error or a named type name.
pub(super) fn is_type_name(s: &str) -> bool {
    let b = s.as_bytes();
    !b.is_empty() && b[0].is_ascii_uppercase() && b[1..].iter().all(u8::is_ascii_alphanumeric)
}

/// A method, parameter or struct field name.
pub(super) fn is_member_name(s: &str) -> bool {
    let b = s.as_bytes();
    !b.is_empty()
        && b[0].is_ascii_lowercase()
        && b[1..]
            .iter()
            .all(|&c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'_')
}

/// `M.n.p` (`wire/interface.md` §8): three components of ASCII digits
/// separated by `.`, with nothing before or after; zero is permitted, a
/// component of more than one digit does not start with `0`, and each
/// component is at most 9007199254740991.
pub(super) fn parse_version(s: &str) -> Result<model::Version, &'static str> {
    let mut parts = [0u64; 3];
    let mut rest = s;
    for (i, slot) in parts.iter_mut().enumerate() {
        let part = if i < 2 {
            let Some((part, tail)) = rest.split_once('.') else {
                return Err("a version is three components M.n.p");
            };
            rest = tail;
            part
        } else {
            rest
        };
        *slot = parse_component(part)?;
    }
    Ok(model::Version {
        major: parts[0],
        minor: parts[1],
        patch: parts[2],
    })
}

fn parse_component(part: &str) -> Result<u64, &'static str> {
    if part.is_empty() {
        return Err("a version component is empty");
    }
    if part.len() > 1 && part.starts_with('0') {
        return Err("a version component of more than one digit starts with 0");
    }
    let mut n: u64 = 0;
    for b in part.bytes() {
        if !b.is_ascii_digit() {
            return Err("a version component holds a character other than an ASCII digit");
        }
        let digit = u64::from(b - b'0');
        if n > (MAX_VERSION_COMPONENT - digit) / 10 {
            return Err("a version component is above 9007199254740991");
        }
        n = n * 10 + digit;
    }
    Ok(n)
}

/// A type, with where it sits.
#[derive(Debug)]
pub(super) struct Ty {
    pub(super) kind: TyKind,
    pub(super) nullable: bool,
    /// For a reference, the offset of its `$ref` string.
    pub(super) ref_at: usize,
}

#[derive(Debug)]
pub(super) enum TyKind {
    Boolean,
    Integer,
    Number,
    String,
    Bytes,
    List(Box<Ty>),
    Map(Box<Ty>),
    Ref(String),
}

impl TyKind {
    fn name(&self) -> &'static str {
        match self {
            TyKind::Boolean => "boolean",
            TyKind::Integer => "integer",
            TyKind::Number => "number",
            TyKind::String => "string",
            TyKind::Bytes => "bytes",
            TyKind::List(_) => "list",
            TyKind::Map(_) => "map",
            TyKind::Ref(_) => "reference",
        }
    }
}

impl Ty {
    /// The list element or map value type.
    pub(super) fn elem(&self) -> Option<&Ty> {
        match &self.kind {
            TyKind::List(e) | TyKind::Map(e) => Some(e),
            _ => None,
        }
    }

    /// The type and every type inside it (list elements, map values), outside
    /// in, without recursion.
    pub(super) fn chain(&self) -> impl Iterator<Item = &Ty> {
        std::iter::successors(Some(self), |t| t.elem())
    }

    /// The type as a phrase: `nullable list of integer`.
    pub(super) fn describe(&self) -> String {
        let mut out = String::new();
        for t in self.chain() {
            if t.nullable {
                out.push_str("nullable ");
            }
            match &t.kind {
                TyKind::List(_) => out.push_str("list of "),
                TyKind::Map(_) => out.push_str("map of "),
                TyKind::Ref(name) => out.push_str(name),
                other => out.push_str(other.name()),
            }
        }
        out
    }

    fn to_model(&self) -> model::Type {
        let kind = match &self.kind {
            TyKind::Boolean => model::Kind::Boolean,
            TyKind::Integer => model::Kind::Integer,
            TyKind::Number => model::Kind::Number,
            TyKind::String => model::Kind::String,
            TyKind::Bytes => model::Kind::Bytes,
            TyKind::List(e) => model::Kind::List(Box::new(e.to_model())),
            TyKind::Map(e) => model::Kind::Map(Box::new(e.to_model())),
            TyKind::Ref(name) => model::Kind::Ref(name.clone()),
        };
        model::Type {
            kind,
            nullable: self.nullable,
        }
    }
}

#[derive(Debug)]
pub(super) struct MethodAt {
    pub(super) name: String,
    pub(super) name_at: usize,
    pub(super) params: Vec<ParamAt>,
    pub(super) result: Option<Ty>,
    /// The listed errors, with the offset of each.
    pub(super) errors: Vec<(String, usize)>,
}

#[derive(Debug)]
pub(super) struct ParamAt {
    pub(super) name: String,
    pub(super) name_at: usize,
    pub(super) schema: Ty,
    /// The default's value, for an optional parameter.
    pub(super) default: Option<Id>,
}

#[derive(Debug)]
pub(super) struct NamedAt {
    pub(super) name: String,
    /// The offset of the `$defs` key.
    pub(super) at: usize,
    pub(super) form: Form,
}

#[derive(Debug)]
pub(super) enum Form {
    Struct {
        fields: Vec<FieldAt>,
        /// The `required` entries, with the offset of each.
        required: Vec<(String, usize)>,
    },
    Enum(Vec<String>),
}

#[derive(Debug)]
pub(super) struct FieldAt {
    pub(super) name: String,
    /// The offset of the field's key.
    pub(super) at: usize,
    pub(super) ty: Ty,
    pub(super) required: bool,
}

#[derive(Debug)]
pub(super) struct ErrorAt {
    pub(super) name: String,
    /// The offset of the `errors` key.
    pub(super) at: usize,
    pub(super) details: Option<Ty>,
}

/// The description a file states, with where its parts sit.
#[derive(Debug)]
pub(super) struct Built {
    pub(super) name: String,
    pub(super) version: model::Version,
    pub(super) methods: Vec<MethodAt>,
    pub(super) errors: Vec<ErrorAt>,
    pub(super) types: Vec<NamedAt>,
}

impl Built {
    /// The description, as the rest of the crate models it.
    pub(super) fn into_model(self, tree: &Tree<'_>) -> model::Description {
        model::Description {
            name: self.name,
            version: self.version,
            methods: self
                .methods
                .into_iter()
                .map(|m| model::Method {
                    name: m.name,
                    params: m
                        .params
                        .into_iter()
                        .map(|p| model::Param {
                            name: p.name,
                            schema: p.schema.to_model(),
                            default: p.default.map(|d| tree.to_json(d)),
                        })
                        .collect(),
                    result: m.result.as_ref().map(Ty::to_model),
                    errors: m.errors.into_iter().map(|(name, _)| name).collect(),
                })
                .collect(),
            errors: self
                .errors
                .into_iter()
                .map(|e| model::DeclaredError {
                    name: e.name,
                    details: e.details.as_ref().map(Ty::to_model),
                })
                .collect(),
            types: self
                .types
                .into_iter()
                .map(|t| model::NamedType {
                    name: t.name,
                    form: match t.form {
                        Form::Struct { fields, .. } => model::NamedForm::Struct(
                            fields
                                .into_iter()
                                .map(|f| model::Field {
                                    name: f.name,
                                    ty: f.ty.to_model(),
                                    required: f.required,
                                })
                                .collect(),
                        ),
                        Form::Enum(values) => model::NamedForm::Enum(values),
                    },
                })
                .collect(),
        }
    }
}

/// Step 3: the description `tree` states, or the first structure fault.
pub(super) fn build(tree: &Tree<'_>) -> Result<Built, Fault> {
    Shape { tree }.root(tree.root)
}

/// A value's JSON type, as a message names it.
pub(super) fn json_type_name(kind: Kind) -> &'static str {
    match kind {
        Kind::Object => "an object",
        Kind::Array => "a list",
        Kind::String => "a string",
        Kind::Number => "a number",
        Kind::True | Kind::False => "a boolean",
        Kind::Null => "null",
    }
}

/// The walk of step 3 over one file.
struct Shape<'t, 'a> {
    tree: &'t Tree<'a>,
}

impl<'t> Shape<'t, '_> {
    fn fault(
        &self,
        at: usize,
        rule: &'static str,
        expected: impl Into<String>,
        message: impl Into<String>,
    ) -> Fault {
        fault(self.tree.data, at, rule, expected, message)
    }

    fn start(&self, id: Id) -> usize {
        self.tree.node(id).start
    }

    fn kind(&self, id: Id) -> Kind {
        self.tree.node(id).kind
    }

    fn text(&self, id: Id) -> &'t str {
        &self.tree.node(id).text
    }

    fn want_kind(&self, id: Id, kind: Kind, what: &str) -> Result<(), Fault> {
        let got = self.kind(id);
        if got == kind {
            return Ok(());
        }
        let want = json_type_name(kind);
        Err(self.fault(
            self.start(id),
            rule::MEMBER_TYPE,
            want,
            format!("{what} must be {want}, not {}", json_type_name(got)),
        ))
    }

    /// The required members are present, then every member is one the
    /// format defines here.
    fn members(
        &self,
        id: Id,
        what: &str,
        allowed: &[&str],
        required: &[&str],
    ) -> Result<(), Fault> {
        for key in required {
            if self.tree.get(id, key).is_none() {
                let spelled = text::string(key);
                return Err(self.fault(
                    self.start(id),
                    rule::MISSING_MEMBER,
                    spelled.clone(),
                    format!("{what} must have the member {spelled}; add it"),
                ));
            }
        }
        for m in &self.tree.node(id).members {
            let key = self.tree.key(m);
            if !allowed.contains(&key) {
                let spelled = text::string(key);
                return Err(self.fault(
                    self.start(m.key),
                    rule::UNKNOWN_MEMBER,
                    format!("no {spelled}"),
                    format!("{what} has no member {spelled} in this format; remove it"),
                ));
            }
        }
        Ok(())
    }

    fn type_name(&self, id: Id, what: &str) -> Result<(), Fault> {
        self.want_kind(id, Kind::String, what)?;
        if !is_type_name(self.text(id)) {
            return Err(self.fault(
                self.start(id),
                rule::NAME_PATTERN,
                TYPE_NAME_PATTERN,
                format!(
                    "{what} {} must match {TYPE_NAME_PATTERN}; rename it",
                    text::string(self.text(id))
                ),
            ));
        }
        Ok(())
    }

    fn member_name(&self, id: Id, what: &str) -> Result<(), Fault> {
        self.want_kind(id, Kind::String, what)?;
        if !is_member_name(self.text(id)) {
            return Err(self.fault(
                self.start(id),
                rule::NAME_PATTERN,
                MEMBER_NAME_PATTERN,
                format!(
                    "{what} {} must match {MEMBER_NAME_PATTERN}; rename it",
                    text::string(self.text(id))
                ),
            ));
        }
        Ok(())
    }

    fn root(&self, id: Id) -> Result<Built, Fault> {
        self.want_kind(id, Kind::Object, "a description")?;
        self.members(
            id,
            "a description",
            &[
                "$defs",
                "errors",
                "format",
                "methods",
                "name",
                "schemaVersion",
                "version",
            ],
            &["format", "methods", "name", "schemaVersion", "version"],
        )?;
        let mut built = Built {
            name: String::new(),
            version: model::Version {
                major: 0,
                minor: 0,
                patch: 0,
            },
            methods: Vec::new(),
            errors: Vec::new(),
            types: Vec::new(),
        };
        for m in &self.tree.node(id).members {
            let v = m.value;
            match self.tree.key(m) {
                "$defs" => built.types = self.defs(v)?,
                "errors" => built.errors = self.errors(v)?,
                "format" => {
                    if !self.tree.is_string(v, FORMAT) {
                        return Err(self.fault(
                            self.start(v),
                            rule::FORMAT_VALUE,
                            text::string(FORMAT),
                            format!("\"format\" must be {}", text::string(FORMAT)),
                        ));
                    }
                }
                "methods" => built.methods = self.methods(v)?,
                "name" => {
                    self.type_name(v, "the interface name")?;
                    built.name = self.text(v).to_string();
                }
                "schemaVersion" => {
                    if !self.tree.is_string(v, SCHEMA_VERSION) {
                        return Err(self.fault(
                            self.start(v),
                            rule::FORMAT_VALUE,
                            text::string(SCHEMA_VERSION),
                            format!(
                                "\"schemaVersion\" must be {}, the version of this format",
                                text::string(SCHEMA_VERSION)
                            ),
                        ));
                    }
                }
                "version" => {
                    self.want_kind(v, Kind::String, "\"version\"")?;
                    built.version = parse_version(self.text(v)).map_err(|why| {
                        self.fault(
                            self.start(v),
                            rule::VERSION_GRAMMAR,
                            "M.n.p",
                            format!(
                                "\"version\" {} must be M.n.p in ASCII digits, no leading zero, each component at most 9007199254740991: {why}",
                                text::string(self.text(v))
                            ),
                        )
                    })?;
                }
                _ => {}
            }
        }
        Ok(built)
    }

    fn defs(&self, id: Id) -> Result<Vec<NamedAt>, Fault> {
        self.want_kind(id, Kind::Object, "\"$defs\"")?;
        let mut types = Vec::new();
        for m in &self.tree.node(id).members {
            let name = self.tree.key(m);
            if !is_type_name(name) {
                return Err(self.fault(
                    self.start(m.key),
                    rule::NAME_PATTERN,
                    TYPE_NAME_PATTERN,
                    format!(
                        "the named type name {} must match {TYPE_NAME_PATTERN}; rename it",
                        text::string(name)
                    ),
                ));
            }
            types.push(self.named_type(name, self.start(m.key), m.value)?);
        }
        Ok(types)
    }

    fn named_type(&self, name: &str, at: usize, id: Id) -> Result<NamedAt, Fault> {
        let shape = |at: usize, why: &str| {
            self.fault(
                at,
                rule::NAMED_TYPE_SHAPE,
                "a closed struct or a string enum",
                format!(
                    "the named type {} must be a closed struct or a string enum: {why}",
                    text::string(name)
                ),
            )
        };
        if self.kind(id) != Kind::Object {
            return Err(shape(
                self.start(id),
                &format!("it is {}", json_type_name(self.kind(id))),
            ));
        }
        let tree = self.tree;
        let ty = tree.get(id, "type");
        if tree.get(id, "enum").is_some() || ty.is_some_and(|t| tree.is_string(t, "string")) {
            self.members(id, "an enum", &["enum", "type"], &["enum", "type"])?;
            if let Some(t) = ty
                && !tree.is_string(t, "string")
            {
                return Err(shape(self.start(t), "an enum's \"type\" is \"string\""));
            }
            let Some(values) = tree.get(id, "enum") else {
                return Err(shape(self.start(id), "an enum has \"enum\""));
            };
            self.want_kind(values, Kind::Array, "\"enum\"")?;
            let items = &tree.node(values).items;
            if items.is_empty() {
                return Err(shape(
                    self.start(values),
                    "\"enum\" must be a list of at least one string",
                ));
            }
            let mut out = Vec::with_capacity(items.len());
            for &v in items {
                if self.kind(v) != Kind::String {
                    return Err(shape(self.start(v), "an enum value must be a string"));
                }
                out.push(self.text(v).to_string());
            }
            return Ok(NamedAt {
                name: name.to_string(),
                at,
                form: Form::Enum(out),
            });
        }
        // An entry is a struct once it says so: "properties",
        // "additionalProperties" or "type": "object". An object with none of
        // these, and none of an enum's marks above, identifies neither kind,
        // so no member can be called missing from it.
        if tree.get(id, "properties").is_none()
            && tree.get(id, "additionalProperties").is_none()
            && !ty.is_some_and(|t| tree.is_string(t, "object"))
        {
            return Err(shape(
                self.start(id),
                "it holds neither an enum's \"enum\" nor a struct's \"properties\", \"additionalProperties\" or \"type\": \"object\"",
            ));
        }
        if let Some(t) = ty
            && !tree.is_string(t, "object")
        {
            return Err(shape(self.start(t), "a struct's \"type\" is \"object\""));
        }
        self.members(
            id,
            "a struct",
            &["additionalProperties", "properties", "required", "type"],
            &["additionalProperties", "properties", "type"],
        )?;
        if let Some(closed) = tree.get(id, "additionalProperties")
            && self.kind(closed) != Kind::False
        {
            return Err(shape(
                self.start(closed),
                "a struct is closed and says so: \"additionalProperties\": false",
            ));
        }
        let mut required = Vec::new();
        if let Some(list) = tree.get(id, "required") {
            self.want_kind(list, Kind::Array, "\"required\"")?;
            for &e in &tree.node(list).items {
                self.member_name(e, "a required field's name")?;
                required.push((self.text(e).to_string(), self.start(e)));
            }
        }
        let Some(properties) = tree.get(id, "properties") else {
            return Err(shape(self.start(id), "a struct has \"properties\""));
        };
        self.want_kind(properties, Kind::Object, "\"properties\"")?;
        let mut fields = Vec::new();
        for f in &tree.node(properties).members {
            let field = tree.key(f);
            if !is_member_name(field) {
                return Err(self.fault(
                    self.start(f.key),
                    rule::NAME_PATTERN,
                    MEMBER_NAME_PATTERN,
                    format!(
                        "a field's name {} must match {MEMBER_NAME_PATTERN}; rename it",
                        text::string(field)
                    ),
                ));
            }
            let ty = self.ty(f.value)?;
            fields.push(FieldAt {
                name: field.to_string(),
                at: self.start(f.key),
                ty,
                required: required.iter().any(|(r, _)| r == field),
            });
        }
        Ok(NamedAt {
            name: name.to_string(),
            at,
            form: Form::Struct { fields, required },
        })
    }

    fn errors(&self, id: Id) -> Result<Vec<ErrorAt>, Fault> {
        self.want_kind(id, Kind::Object, "\"errors\"")?;
        let mut errors = Vec::new();
        for m in &self.tree.node(id).members {
            let name = self.tree.key(m);
            if !is_type_name(name) {
                return Err(self.fault(
                    self.start(m.key),
                    rule::NAME_PATTERN,
                    TYPE_NAME_PATTERN,
                    format!(
                        "a declared error's name {} must match {TYPE_NAME_PATTERN}; rename it",
                        text::string(name)
                    ),
                ));
            }
            self.want_kind(m.value, Kind::Object, "a declared error")?;
            self.members(m.value, "a declared error", &["details"], &[])?;
            let mut details = None;
            if let Some(d) = self.tree.get(m.value, "details") {
                let ty = self.ty(d)?;
                if ty.nullable {
                    return Err(self.fault(
                        self.start(d),
                        rule::NULLABLE_DETAILS,
                        "a details type that is not nullable",
                        format!(
                            "details absent and details null are the same thing, so the details type of {} is not nullable; remove the null",
                            text::string(name)
                        ),
                    ));
                }
                details = Some(ty);
            }
            errors.push(ErrorAt {
                name: name.to_string(),
                at: self.start(m.key),
                details,
            });
        }
        Ok(errors)
    }

    fn methods(&self, id: Id) -> Result<Vec<MethodAt>, Fault> {
        self.want_kind(id, Kind::Array, "\"methods\"")?;
        let mut methods = Vec::new();
        for &mid in &self.tree.node(id).items {
            self.want_kind(mid, Kind::Object, "a method")?;
            self.members(
                mid,
                "a method",
                &["errors", "name", "params", "result"],
                &["name", "params"],
            )?;
            let mut method = MethodAt {
                name: String::new(),
                name_at: 0,
                params: Vec::new(),
                result: None,
                errors: Vec::new(),
            };
            for m in &self.tree.node(mid).members {
                let v = m.value;
                match self.tree.key(m) {
                    "errors" => {
                        self.want_kind(v, Kind::Array, "a method's \"errors\"")?;
                        for &e in &self.tree.node(v).items {
                            self.type_name(e, "an error's name")?;
                            method
                                .errors
                                .push((self.text(e).to_string(), self.start(e)));
                        }
                    }
                    "name" => {
                        self.member_name(v, "a method's name")?;
                        method.name = self.text(v).to_string();
                        method.name_at = self.start(v);
                    }
                    "params" => {
                        self.want_kind(v, Kind::Array, "\"params\"")?;
                        for &p in &self.tree.node(v).items {
                            method.params.push(self.param(p)?);
                        }
                    }
                    "result" => method.result = Some(self.ty(v)?),
                    _ => {}
                }
            }
            methods.push(method);
        }
        Ok(methods)
    }

    fn param(&self, id: Id) -> Result<ParamAt, Fault> {
        self.want_kind(id, Kind::Object, "a parameter")?;
        self.members(
            id,
            "a parameter",
            &["default", "name", "schema"],
            &["name", "schema"],
        )?;
        let (Some(name), Some(schema)) = (self.tree.get(id, "name"), self.tree.get(id, "schema"))
        else {
            return Err(self.fault(
                self.start(id),
                rule::MISSING_MEMBER,
                "\"name\"",
                "a parameter must have a name and a schema",
            ));
        };
        self.member_name(name, "a parameter's name")?;
        // The default is judged by step 4, against the schema.
        let schema = self.ty(schema)?;
        Ok(ParamAt {
            name: self.text(name).to_string(),
            name_at: self.start(name),
            schema,
            default: self.tree.get(id, "default"),
        })
    }

    /// One type (`wire/interface.md` §4).
    fn ty(&self, id: Id) -> Result<Ty, Fault> {
        let tree = self.tree;
        let bad = |at: usize, why: &str| {
            self.fault(
                at,
                rule::TYPE_SHAPE,
                "a type of the format",
                format!("this is not a type of the format: {why}"),
            )
        };
        if self.kind(id) != Kind::Object {
            return Err(bad(
                self.start(id),
                &format!("a type is an object, not {}", json_type_name(self.kind(id))),
            ));
        }
        let node = tree.node(id);
        if let Some(r) = tree.get(id, "$ref") {
            if node.members.len() != 1 {
                return Err(bad(
                    self.start(id),
                    "a reference is exactly {\"$ref\": \"#/$defs/<Name>\"}",
                ));
            }
            return self.reference(r, false);
        }
        if let Some(pair) = tree.get(id, "anyOf") {
            let pair_node = tree.node(pair);
            let first = pair_node.items.first().copied();
            let well_formed = node.members.len() == 1
                && pair_node.kind == Kind::Array
                && pair_node.items.len() == 2
                && super::role::is_null_type(tree, pair_node.items[1])
                && first.is_some_and(|f| {
                    self.kind(f) == Kind::Object
                        && tree.node(f).members.len() == 1
                        && tree.get(f, "$ref").is_some()
                });
            let target = first.and_then(|f| tree.get(f, "$ref"));
            return match target {
                Some(target) if well_formed => self.reference(target, true),
                _ => Err(bad(
                    self.start(id),
                    "anyOf appears only as {\"anyOf\": [{\"$ref\": \"#/$defs/<Name>\"}, {\"type\": \"null\"}]}",
                )),
            };
        }
        let ty = tree.get(id, "type");
        let additional = tree.get(id, "additionalProperties");
        // "properties", "enum" and "additionalProperties": false each mark a
        // struct or an enum written in place: only a struct says it is closed
        // with false, so the marker is enough even when "type" is absent or is
        // not "object". A map's "additionalProperties" is a type; any other
        // value there (true included) is a malformed map, which the map
        // branch below reports as type-shape.
        if tree.get(id, "enum").is_some()
            || tree.get(id, "properties").is_some()
            || additional.is_some_and(|a| self.kind(a) == Kind::False)
        {
            return Err(self.fault(
                self.start(id),
                rule::INLINE_NAMED_TYPE,
                "{\"$ref\": \"#/$defs/<Name>\"}",
                "a struct or an enum is written in \"$defs\" and referred to by \"$ref\"; move it there",
            ));
        }
        let Some(ty) = ty else {
            return Err(bad(
                self.start(id),
                "a type has \"type\", \"$ref\" or \"anyOf\"",
            ));
        };
        let ty_node = tree.node(ty);
        let (base, nullable) = match ty_node.kind {
            Kind::String => (ty_node.text.as_str(), false),
            Kind::Array
                if ty_node.items.len() == 2
                    && self.kind(ty_node.items[0]) == Kind::String
                    && tree.is_string(ty_node.items[1], "null")
                    && !tree.is_string(ty_node.items[0], "null") =>
            {
                (self.text(ty_node.items[0]), true)
            }
            _ => {
                return Err(bad(
                    self.start(ty),
                    "\"type\" is one type name, or a type name and \"null\"",
                ));
            }
        };
        let (mut kind, allowed): (TyKind, &[&str]) = match base {
            "boolean" => (TyKind::Boolean, &["type"]),
            "integer" => (TyKind::Integer, &["type"]),
            "number" => (TyKind::Number, &["type"]),
            "string" => {
                let mut kind = TyKind::String;
                if let Some(encoding) = tree.get(id, "contentEncoding") {
                    if !tree.is_string(encoding, "base64") {
                        return Err(bad(self.start(encoding), "the only encoding is \"base64\""));
                    }
                    kind = TyKind::Bytes;
                }
                (kind, &["contentEncoding", "type"])
            }
            "array" => {
                if tree.get(id, "items").is_none() {
                    return Err(bad(self.start(id), "a list has \"items\""));
                }
                // The element type is read below, in member order, so that a
                // keyword out of place before "items" is reported first; the
                // kind here is replaced there.
                (TyKind::Boolean, &["items", "type"])
            }
            "object" => {
                let Some(additional) = additional else {
                    return Err(bad(
                        self.start(id),
                        "a map has \"additionalProperties\", the type of its values",
                    ));
                };
                if self.kind(additional) != Kind::Object {
                    return Err(bad(
                        self.start(additional),
                        &format!(
                            "a map's \"additionalProperties\" is the type of its values, an object, not {}",
                            json_type_name(self.kind(additional))
                        ),
                    ));
                }
                // As for a list: the value type is read below, in member order.
                (TyKind::Boolean, &["additionalProperties", "type"])
            }
            other => {
                return Err(bad(
                    self.start(ty),
                    &format!("{} is not a type of the format", text::string(other)),
                ));
            }
        };
        for m in &node.members {
            let key = tree.key(m);
            if !allowed.contains(&key) {
                return Err(bad(
                    self.start(m.key),
                    &format!("the keyword {} is not allowed here", text::string(key)),
                ));
            }
            match key {
                "items" => kind = TyKind::List(Box::new(self.ty(m.value)?)),
                "additionalProperties" => kind = TyKind::Map(Box::new(self.ty(m.value)?)),
                _ => {}
            }
        }
        Ok(Ty {
            kind,
            nullable,
            ref_at: 0,
        })
    }

    fn reference(&self, id: Id, nullable: bool) -> Result<Ty, Fault> {
        self.want_kind(id, Kind::String, "\"$ref\"")?;
        let target = self.text(id);
        match target.strip_prefix(REF_PREFIX) {
            Some(name) if is_type_name(name) => Ok(Ty {
                kind: TyKind::Ref(name.to_string()),
                nullable,
                ref_at: self.start(id),
            }),
            _ => Err(self.fault(
                self.start(id),
                rule::NAME_PATTERN,
                "#/$defs/<Name>",
                format!(
                    "a reference is \"#/$defs/<Name>\", the name matching {TYPE_NAME_PATTERN}, not {}",
                    text::string(target)
                ),
            )),
        }
    }
}

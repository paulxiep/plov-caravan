//! What a Rust type looks like on the wire, stated at compile time.
//!
//! `#[derive(WireShape)]` implements [`WireType`] for a struct or an enum, and
//! this module implements it for the leaf and container types the wire carries.
//! A described wagon's build-time checks read these constants and follow these
//! associated types. Only [`WireType::PRESENCE`] is read when a call is made:
//! the required fields a declared error's details must carry.
//!
//! A struct exposes the names of its immediate fields in [`WireType::FORM`] and
//! the type of field `I` as `<T as Field<I>>::Ty`. Starting from the types a
//! trait's signatures name, the checks follow those associated types through
//! the description's named types, so a type reached only through another one is
//! checked without being imported beside the wagon.

use super::presence::Node;
use crate::RpcError;

/// The wire type of a Rust type, with `Option` and `Box` seen through.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Kind {
    /// What a struct's field lookup gives for a field the struct does not
    /// have, and the kind of a type whose `#[derive(WireShape)]` refused it.
    /// Either has already been reported, so every check of it passes.
    Absent,
    Boolean,
    Integer,
    Number,
    String,
    Bytes,
    List,
    Map,
    /// A struct or an enum with `#[derive(WireShape)]`.
    Named,
}

impl Kind {
    /// The name the description format uses for this kind.
    pub const fn name(self) -> &'static str {
        match self {
            Kind::Absent => "absent",
            Kind::Boolean => "boolean",
            Kind::Integer => "integer",
            Kind::Number => "number",
            Kind::String => "string",
            Kind::Bytes => "bytes",
            Kind::List => "a list",
            Kind::Map => "a map",
            Kind::Named => "a named type",
        }
    }

    /// Equality usable in a constant.
    pub const fn is(self, other: Kind) -> bool {
        self as u8 == other as u8
    }
}

/// A named type's immediate contents: its fields or its values.
#[derive(Clone, Copy, Debug)]
pub enum Form {
    /// Not a named type.
    Other,
    /// A struct's fields, in declaration order.
    Struct(&'static [FieldInfo]),
    /// An enum's values, in declaration order.
    Enum(&'static [VariantInfo]),
}

/// One field of a struct with `#[derive(WireShape)]`.
#[derive(Clone, Copy, Debug)]
pub struct FieldInfo {
    /// The name on the wire, as Serde writes it.
    pub wire: &'static str,
    /// The field's Rust name, for messages.
    pub rust: &'static str,
    /// Whether the field must be present: true unless it has `#[serde(default)]`.
    pub required: bool,
}

/// One value of an enum with `#[derive(WireShape)]`.
#[derive(Clone, Copy, Debug)]
pub struct VariantInfo {
    /// The value on the wire, as Serde writes it.
    pub wire: &'static str,
    /// The variant's Rust name, for messages.
    pub rust: &'static str,
}

/// The wire shape of a Rust type.
#[diagnostic::on_unimplemented(
    message = "`{Self}` has no wire shape, so it cannot be used in a described wagon",
    label = "no wire shape",
    note = "derive `caravan_rpc::WireShape` on each struct and enum the description names; the wire also carries `bool`, integers, `f32`, `f64`, `String`, bytes (`caravan_rpc::Bytes`; `Vec<u8>` only in a parameter or a result), `Vec<T>`, `HashMap<String, T>`, `BTreeMap<String, T>`, `Option<T>` and `Box<T>`"
)]
pub trait WireType {
    /// The wire type, with `Option` and `Box` seen through.
    const KIND: Kind;
    /// Whether the value may be `null`: an `Option`.
    const NULLABLE: bool = false;
    /// Whether an `Option` holds another `Option`, which the wire cannot tell apart.
    const NULLABLE_TWICE: bool = false;
    /// The wire type of `Vec<Self>`: a list, or bytes for `u8`.
    const IN_VEC: Kind = Kind::List;
    /// Whether the type holds a `Vec<u8>`, itself or inside an `Option`, a
    /// `Box`, a list or a map (not inside a named type, whose own derive
    /// checks its fields). Serde writes such a `Vec<u8>` as a list of
    /// integers; it is bytes on the wire only where the SDK applies its
    /// base64 codec, so a described wagon refuses it everywhere else.
    const RAW_BYTES: bool = false;
    /// The values an integer or floating-point type holds, with `Option` and
    /// `Box` seen through: what a described default is checked against.
    const NUMERIC: Numeric = Numeric::Other;
    /// A named type's name in the description.
    const NAME: &'static str = "";
    /// A named type's Rust name, for messages.
    const RUST_NAME: &'static str = "";
    /// A named type's fields or values.
    const FORM: Form = Form::Other;
    /// Where a value of this type holds structs, and which of their fields
    /// are required: the graph the codec checks a declared error's details
    /// against ([`super::presence`]). A struct's is a `static` its derive
    /// emits, so a recursive type is a cycle of references; a type that holds
    /// no struct is [`Node::Leaf`].
    const PRESENCE: &'static Node = &Node::Leaf;
    /// [`WireType::PRESENCE`], as a function a derived struct's field refers
    /// to by address ([`Node::Defer`]).
    fn presence() -> &'static Node {
        Self::PRESENCE
    }
    /// A list's element type or a map's value type, with `Option` and `Box`
    /// seen through.
    type Elem: ?Sized;
    /// The type with `Option` and `Box` removed.
    type NonNull: ?Sized;
    /// [`WireType::NonNull`], except for [`Absent`], which gives `R`: an edge
    /// check on a field the struct does not have then compares `R` with itself.
    type OrElse<R: ?Sized>: ?Sized;
}

/// The type of field `I` of a struct with `#[derive(WireShape)]`.
pub trait Field<const I: usize> {
    type Ty: ?Sized;
}

/// The index [`field_index`] gives for a field a struct does not have.
pub const NO_INDEX: usize = usize::MAX;

/// The index [`member_index`] gives for any member of a map: a map's
/// "field" at this index is its value type.
///
/// [`member_index`]: super::check::member_index
pub const MAP_MEMBER: usize = usize::MAX - 1;

/// Every type has a field at [`NO_INDEX`], and it is [`Absent`].
impl<T: ?Sized> Field<NO_INDEX> for T {
    type Ty = Absent;
}

/// A map's member, whatever its key, is a value of the map's value type.
impl<V, S> Field<MAP_MEMBER> for std::collections::HashMap<String, V, S> {
    type Ty = V;
}

/// A map's member, whatever its key, is a value of the map's value type.
impl<V> Field<MAP_MEMBER> for std::collections::BTreeMap<String, V> {
    type Ty = V;
}

/// The type of a field a struct does not have.
pub struct Absent;

impl WireType for Absent {
    const KIND: Kind = Kind::Absent;
    type Elem = Absent;
    type NonNull = Absent;
    type OrElse<R: ?Sized> = R;
}

/// What values a leaf type holds, for the check that a described default fits
/// the Rust type that receives it.
#[derive(Clone, Copy, Debug)]
pub enum Numeric {
    /// Not an integer or a floating-point type.
    Other,
    /// An integer type: the least and the greatest value it holds within the
    /// wire's integers, ±(2^53 − 1).
    Integer {
        rust: &'static str,
        min: i64,
        max: i64,
    },
    /// A floating-point type; `single` for `f32`, which holds fewer values
    /// than the wire's numbers.
    Float { rust: &'static str, single: bool },
}

/// The wire's integer bound, as [`Numeric::Integer`] states a range in it.
const fn clamp(v: i128) -> i64 {
    let max = crate::codec::MAX_SAFE_INT as i128;
    if v > max {
        max as i64
    } else if v < -max {
        -max as i64
    } else {
        v as i64
    }
}

macro_rules! leaf {
    ($kind:ident: $($ty:ty),*) => {
        $(
            impl WireType for $ty {
                const KIND: Kind = Kind::$kind;
                type Elem = Absent;
                type NonNull = Self;
                type OrElse<R: ?Sized> = Self;
            }
        )*
    };
}

macro_rules! integer {
    ($($ty:ident),*) => {
        $(
            impl WireType for $ty {
                const KIND: Kind = Kind::Integer;
                const NUMERIC: Numeric = Numeric::Integer {
                    rust: stringify!($ty),
                    min: clamp($ty::MIN as i128),
                    max: clamp($ty::MAX as i128),
                };
                type Elem = Absent;
                type NonNull = Self;
                type OrElse<R: ?Sized> = Self;
            }
        )*
    };
}

leaf!(Boolean: bool);
integer!(i8, i16, i32, i64, isize, u16, u32, u64, usize);
leaf!(String: String);
leaf!(Bytes: crate::codec::Bytes);

impl WireType for f32 {
    const KIND: Kind = Kind::Number;
    const NUMERIC: Numeric = Numeric::Float {
        rust: "f32",
        single: true,
    };
    type Elem = Absent;
    type NonNull = Self;
    type OrElse<R: ?Sized> = Self;
}

impl WireType for f64 {
    const KIND: Kind = Kind::Number;
    const NUMERIC: Numeric = Numeric::Float {
        rust: "f64",
        single: false,
    };
    type Elem = Absent;
    type NonNull = Self;
    type OrElse<R: ?Sized> = Self;
}

/// `u8` is an integer, and `Vec<u8>` is bytes where the codec carries it as
/// bytes (see [`WireType::RAW_BYTES`]).
impl WireType for u8 {
    const KIND: Kind = Kind::Integer;
    const IN_VEC: Kind = Kind::Bytes;
    const NUMERIC: Numeric = Numeric::Integer {
        rust: "u8",
        min: 0,
        max: 255,
    };
    type Elem = Absent;
    type NonNull = Self;
    type OrElse<R: ?Sized> = Self;
}

impl<T: WireType> WireType for Vec<T> {
    const KIND: Kind = T::IN_VEC;
    const RAW_BYTES: bool = T::IN_VEC.is(Kind::Bytes) || T::RAW_BYTES;
    const PRESENCE: &'static Node = &Node::List(T::PRESENCE);
    type Elem = T;
    type NonNull = Self;
    type OrElse<R: ?Sized> = Self;
}

impl<V: WireType, S> WireType for std::collections::HashMap<String, V, S> {
    const KIND: Kind = Kind::Map;
    const RAW_BYTES: bool = V::RAW_BYTES;
    const PRESENCE: &'static Node = &Node::Map(V::PRESENCE);
    type Elem = V;
    type NonNull = Self;
    type OrElse<R: ?Sized> = Self;
}

impl<V: WireType> WireType for std::collections::BTreeMap<String, V> {
    const KIND: Kind = Kind::Map;
    const RAW_BYTES: bool = V::RAW_BYTES;
    const PRESENCE: &'static Node = &Node::Map(V::PRESENCE);
    type Elem = V;
    type NonNull = Self;
    type OrElse<R: ?Sized> = Self;
}

impl<T: WireType> WireType for Option<T> {
    const KIND: Kind = T::KIND;
    const NULLABLE: bool = true;
    const NULLABLE_TWICE: bool = T::NULLABLE;
    const RAW_BYTES: bool = T::RAW_BYTES;
    const NUMERIC: Numeric = T::NUMERIC;
    const NAME: &'static str = T::NAME;
    const RUST_NAME: &'static str = T::RUST_NAME;
    const FORM: Form = T::FORM;
    const PRESENCE: &'static Node = T::PRESENCE;
    type Elem = T::Elem;
    type NonNull = T::NonNull;
    type OrElse<R: ?Sized> = T::NonNull;
}

impl<T: WireType + ?Sized> WireType for Box<T> {
    const KIND: Kind = T::KIND;
    const NULLABLE: bool = T::NULLABLE;
    const NULLABLE_TWICE: bool = T::NULLABLE_TWICE;
    const RAW_BYTES: bool = T::RAW_BYTES;
    const NUMERIC: Numeric = T::NUMERIC;
    const NAME: &'static str = T::NAME;
    const RUST_NAME: &'static str = T::RUST_NAME;
    const FORM: Form = T::FORM;
    const PRESENCE: &'static Node = T::PRESENCE;
    type Elem = T::Elem;
    type NonNull = T::NonNull;
    type OrElse<R: ?Sized> = T::NonNull;
}

/// The errors a method's error type declares.
#[diagnostic::on_unimplemented(
    message = "`{Self}` does not declare its errors, so it cannot be the error type of a described wagon",
    label = "declares no errors",
    note = "derive `caravan_rpc::WagonError` on the method's error enum, or return `caravan_rpc::RpcError` from a method that declares no errors"
)]
pub trait DeclaredErrors {
    /// The error type's Rust name, for messages.
    const RUST_NAME: &'static str;
    /// The declared errors, in declaration order.
    const ERRORS: &'static [ErrorInfo];
    /// Set when `#[derive(WagonError)]` refused the type and reported why: the
    /// checks then report nothing more about it.
    const REFUSED: bool = false;
}

/// One declared error: a variant of an enum with `#[derive(WagonError)]`.
#[derive(Clone, Copy, Debug)]
pub struct ErrorInfo {
    /// The error's name in the description and its code on the wire.
    pub wire: &'static str,
    /// The variant's Rust name, for messages.
    pub rust: &'static str,
    /// Whether the variant has a `details` field.
    pub details: bool,
}

/// The details type of declared error `I`.
pub trait ErrorDetails<const I: usize> {
    type Ty: ?Sized;
}

/// Every type has error details at [`NO_INDEX`], and they are [`Absent`].
impl<T: ?Sized> ErrorDetails<NO_INDEX> for T {
    type Ty = Absent;
}

/// A method that returns `RpcError` declares no errors.
impl DeclaredErrors for RpcError {
    const RUST_NAME: &'static str = "RpcError";
    const ERRORS: &'static [ErrorInfo] = &[];
}
